// Command ocellus 为 Ocellus 服务端主入口，集成业务库，运行时与内置插件宿主，并提供 node create 子命令。
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/auth"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/plugin"
	"github.com/ccobcode/ocellus/internal/router"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// version 由构建经 -ldflags 注入；节点版本不一致时自动更新至该版本。
var version = "dev"

func main() {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	if len(os.Args) > 1 {
		err := command(context.Background(), os.Args[1:], os.Stdout, os.Stderr)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ocellus:", err)
		}
		switch {
		case errors.Is(err, errUsage):
			os.Exit(2)
		case err != nil:
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.Error("ocellus exited with error", "err", err)
		os.Exit(1)
	}
}

func run() error {
	// SIGHUP 触发停机：插件位于独立进程组，需由停机流程关闭。
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	secrets, err := rt.PrepareSecrets(cfg.Home, rt.Secrets{
		AuthSecret:     cfg.AuthSecret,
		AgentSecretKey: cfg.AgentSecretKey,
	})
	if err != nil {
		return err
	}
	cfg.AuthSecret = secrets.AuthSecret
	cfg.AgentSecretKey = secrets.AgentSecretKey

	ln, err := net.Listen("tcp", cfg.PublicListenAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.PublicListenAddr, err)
	}

	releaseHome, err := rt.LockHome(ctx, cfg.Home, 5*time.Second)
	if err != nil {
		_ = ln.Close()
		return fmt.Errorf("acquire instance lock on %s: %w", cfg.Home, err)
	}
	defer releaseHome()

	pgDB, err := pgdb.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		_ = ln.Close()
		return err
	}
	defer pgDB.Close()

	hub := rt.NewChangesHub()
	st, err := assemble(ctx, cfg, pgDB, hub)
	if err != nil {
		_ = ln.Close()
		return err
	}
	defer st.svc.Bridges.CloseAllPooled()
	// 返回时先取消 ctx 并等待后台循环退出，再由上方 defer 关闭连接池与数据库。
	var loops sync.WaitGroup
	defer func() {
		stop()
		loops.Wait()
	}()
	st.start(ctx, &loops)
	svc, rtHost, handler, closing := st.svc, st.rtHost, st.handler, st.closing

	srv := &http.Server{
		Addr:              cfg.PublicListenAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	srv.RegisterOnShutdown(rtHost.BeginShutdown)
	srv.RegisterOnShutdown(hub.Close)
	srv.RegisterOnShutdown(func() { close(closing) })

	errCh := make(chan error, 1)
	go func() {
		slog.Info("ocellus listening",
			"addr", cfg.PublicListenAddr,
			"home", cfg.Home,
			"plugins", strings.Join(cfg.PluginsDirs, ","),
			"expkit_builtin_rules", svc.Expkit.BundledRulesPath(),
			"expkit_rules", svc.Expkit.RulesPath(),
		)
		if serveErr := srv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			errCh <- serveErr
		}
		close(errCh)
	}()

	var serveErr error
	select {
	case <-ctx.Done():
	case serveErr = <-errCh:
	}
	shutCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	httpErr := srv.Shutdown(shutCtx)
	agentCtx, cancelAgent := context.WithTimeout(context.Background(), 30*time.Second)
	rtHost.Close(agentCtx)
	cancelAgent()
	return errors.Join(serveErr, httpErr)
}

type stack struct {
	svc       *wiring.Services
	deliverer *hook.Deliverer
	rtHost    *rt.Host
	hub       *rt.ChangesHub
	handler   http.Handler
	closing   chan struct{}
}

// assemble 按依赖顺序装配进程：流水投递 -> 领域 Service -> 内置插件与运行时 -> 表单端口与路由；失败时关闭已打开的运行时。
func assemble(ctx context.Context, cfg config.Config, pgDB *sql.DB, hub *rt.ChangesHub) (*stack, error) {
	st := &stack{deliverer: hook.NewDeliverer(journal.NewQueue(pgDB), hub), hub: hub, closing: make(chan struct{})}
	forms := &wiring.RuntimeForms{}
	dockerClient := docker.NewClient(cfg.DockerSocket)
	sealer, err := rt.NewSealer(rt.Secrets{AuthSecret: cfg.AuthSecret, AgentSecretKey: cfg.AgentSecretKey})
	if err != nil {
		return nil, err
	}
	svc := wiring.NewServices(wiring.Infra{
		DB:                 pgDB,
		Deliverer:          st.deliverer,
		Docker:             dockerClient,
		Forms:              forms,
		Home:               cfg.Home,
		ExpkitRulesDir:     cfg.ExpkitRulesDir,
		ExpkitExportHost:   cfg.ExpkitExportHost,
		ExpkitExportDomain: cfg.ExpkitExportDomain,
		BridgeListenAddr:   cfg.BridgeListenAddr,
		Browser: browser.Config{
			Home:          cfg.Home,
			ServiceDir:    cfg.Browser.Dir,
			MaxContainers: cfg.Browser.MaxContainers,
			IdleStop:      cfg.Browser.Idle,
			NanoCPUs:      cfg.Browser.NanoCPUs,
			MemoryBytes:   cfg.Browser.MemoryBytes,
			PidsLimit:     cfg.Browser.PidsLimit,
			ShmBytes:      cfg.Browser.ShmBytes,
			Helper:        rt.WorkspaceHelper,
		},
		BrowserEngine: dockerClient,
		Sealer:        sealer,
	})
	st.svc = svc

	builtinOcellus := plugin.New(plugin.Deps{Services: svc, Motive: st.deliverer})

	rtHost, err := rt.Open(ctx, rt.Options{
		Home:             cfg.Home,
		DatabaseURL:      cfg.DatabaseURL,
		AuthSecret:       cfg.AuthSecret,
		AgentSecretKey:   cfg.AgentSecretKey,
		WorkspaceNetwork: cfg.WorkspaceNetwork,
		Developer:        cfg.Developer,
		PluginsDirs:      cfg.PluginsDirs,
		PluginWatch:      cfg.PluginWatch,
		Builtins:         []rt.Plugin{builtinOcellus},
		Changes:          hub,
		WorkspaceIDs:     svc.Organizations.WorkspaceIDs,
		WorkspaceBridge: &rt.WorkspaceBridge{
			ServeConn: svc.Bridges.ServeContainerConn,
			Policy: func(ctx context.Context, workspaceID int64) (rt.WorkspaceBridgePolicy, error) {
				pol, err := svc.Bridges.OrgPolicy(ctx, workspaceID)
				return rt.WorkspaceBridgePolicy{HasDefault: pol.HasDefault, Tun: pol.Tun}, err
			},
			DialContext: func(ctx context.Context, workspaceID int64, network, addr string) (net.Conn, error) {
				return svc.Bridges.DialForOrg(ctx, workspaceID, "", network, addr)
			},
		},
		LookupWorkspace: func(ctx context.Context, id int64) (rt.WorkspaceInfo, error) {
			if id == organization.AuthorWorkspaceID {
				return rt.WorkspaceInfo{
					Exists:      true,
					Name:        organization.AuthorWorkspaceName,
					Description: "Isolated platform workspace for authoring and validating Expkit and fingerprint rules.",
				}, nil
			}
			o, err := svc.Organizations.Get(ctx, id)
			if errors.Is(err, organization.ErrNotFound) {
				issued, ierr := svc.Organizations.Issued(ctx, id)
				return rt.WorkspaceInfo{Foreign: !issued}, ierr
			}
			if err != nil {
				return rt.WorkspaceInfo{}, err
			}
			return rt.WorkspaceInfo{
				Exists:      true,
				Name:        o.Name,
				Description: o.Description,
			}, nil
		},
		UserOf: func(ctx context.Context) string {
			if c, ok := auth.ClaimsFromContext(ctx); ok && c != nil {
				return c.Username
			}
			return ""
		},
	})
	if err != nil {
		return nil, err
	}
	st.rtHost = rtHost
	forms.Bind(rtHost)
	dockerClient.SetSocketResolver(func() string {
		_, sock := rtHost.SandboxDocker()
		return sock
	})
	svc.Expkit.SetDefaultImage(func() string {
		img, _ := rtHost.SandboxDocker()
		return img
	})

	st.handler, err = router.New(router.Deps{
		Services:     svc,
		Config:       cfg,
		PingDB:       pgDB.PingContext,
		NodeReleases: &node.Releases{Dir: cfg.NodesDir, Version: version},
		Docker:       dockerClient,
		Agent:        rtHost.AgentHandler(),
		Completer:    rtHost,
		MCP:          rtHost,
		Editor:       rtHost.EditorHandler(),
		Plugins:      rtHost.PluginsHandler(),
		Changes:      hub,
		Closing:      st.closing,
	})
	if err != nil {
		rtHost.Close(context.Background())
		return nil, err
	}
	return st, nil
}

func (st *stack) start(ctx context.Context, loops *sync.WaitGroup) {
	svc := st.svc
	if err := svc.Bridges.StartGateway(ctx); err != nil {
		slog.Warn("bridge external gateway listener unavailable", "err", err)
	}
	loops.Go(func() { svc.Run(ctx) })
	loops.Go(func() {
		st.deliverer.Run(ctx, hook.NewMotiveSync(svc.MotiveReaders(), st.rtHost.PluginsHandler), svc.Reactions(st.rtHost))
	})
	loops.Go(func() {
		hook.NewNoticeWatch(hook.NoticePorts{
			Notifications: svc.Notifications,
			Organizations: svc.Organizations,
			Surveys:       svc.Surveys,
			Probes:        svc.Probes,
			Workspaces:    st.rtHost,
			Plugins:       st.rtHost.PluginsHandler,
			Changes:       st.hub,
		}).Run(ctx)
	})
	loops.Go(func() { svc.Journal.RunRetention(ctx) })
	cleanCtx, cancelClean := context.WithTimeout(ctx, 5*time.Second)
	if removed, cleanErr := svc.Expkit.CleanupOrphans(cleanCtx); cleanErr != nil {
		slog.Warn("expkit orphan container cleanup skipped", "err", cleanErr)
	} else if removed > 0 {
		slog.Info("expkit cleaned orphan containers", "count", removed)
	}
	cancelClean()
}
