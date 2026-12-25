package browser

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/docker"
)

const (
	Image            = "ocellus-sandbox:latest"
	containerNetwork = "ocellus-sandbox" // enable_icc=false bridge，隔离同网段容器互访

	labelRole     = "ocellus.role"
	labelInstance = "ocellus.instance"
	labelOrg      = "ocellus.organization_id"
	labelCode     = "ocellus.browser_code"   // 浏览器服务代码摘要，仅接管摘要匹配的既有容器
	labelStrict   = "ocellus.browser_strict" // 建容器时的 strict 网桥策略（true 为 --network=none），仅接管与现行策略一致的既有容器
	containerRole = "browser"

	serviceMount    = "/opt/ocellus-browser"
	helperPath      = "/usr/local/bin/ocellus-workspace"
	serviceAddr     = "127.0.0.1:8080"
	bridgeRelayAddr = "127.0.0.1:1080"

	startTimeout = 90 * time.Second
	readyTimeout = 30 * time.Second
)

type Engine interface {
	ImageArch(ctx context.Context, image string) (string, error)
	RunService(ctx context.Context, spec docker.ServiceSpec) (string, error)
	Block(ctx context.Context, id, image string, helper []byte, targets []string) error
	DialExec(ctx context.Context, id string, cmd ...string) (net.Conn, error)
	ListContainers(ctx context.Context, labels map[string]string) ([]docker.ServiceContainer, error)
	ContainerEnv(ctx context.Context, id string) ([]string, error)
	RemoveContainer(ctx context.Context, id string) error
}

type Config struct {
	Home            string // 短哈希写入容器名与标签以区分多实例
	ServiceDir      string
	MaxContainers   int
	IdleStop        time.Duration
	NanoCPUs        int64
	MemoryBytes     int64
	PidsLimit       int64
	ShmBytes        int64
	Helper          func(arch string) ([]byte, error)
	ServeBridgeConn func(ctx context.Context, orgID int64, conn net.Conn)
	BridgePolicy    func(ctx context.Context, orgID int64) (hasDefault, strict bool, err error)
}

var errNoContainer = errors.New("organization has no running browser container")

type orgContainer struct {
	orgID     int64
	id        string
	client    *Client
	dial      func(context.Context) (net.Conn, error)
	stopRelay func()
	gone      atomic.Bool

	// 以下字段受 pool.mu 保护。
	since      time.Time
	users      int
	lastUsed   time.Time
	emptySince time.Time
}

type startCall struct {
	done chan struct{}
	err  error
}

// pool 管理单实例的组织浏览器容器池，按组织串行启动。
type pool struct {
	engine   Engine
	cfg      Config
	instance string

	mu       sync.Mutex
	running  map[int64]*orgContainer
	starting map[int64]*startCall
}

func newPool(engine Engine, cfg Config) *pool {
	cfg.MaxContainers = max(cfg.MaxContainers, 1)
	sum := sha256.Sum256([]byte(cfg.Home))
	return &pool{engine: engine, cfg: cfg, instance: hex.EncodeToString(sum[:4]), running: map[int64]*orgContainer{}, starting: map[int64]*startCall{}}
}

func (p *pool) labels() map[string]string {
	return map[string]string{labelRole: containerRole, labelInstance: p.instance}
}

func (p *pool) name(orgID int64) string {
	return fmt.Sprintf("ocellus-%s-browser-%d", p.instance, orgID)
}

// acquire 获取并递增组织容器使用计数（调用方须配对 release）；start 为 true 时按需启动，超限时返回 ErrBusy。
func (p *pool) acquire(ctx context.Context, orgID int64, start bool) (*orgContainer, error) {
	p.mu.Lock()
	for {
		if c := p.running[orgID]; c != nil {
			if !c.gone.Load() {
				c.users++
				p.mu.Unlock()
				return c, nil
			}
			p.dropLocked(c)
		}
		if !start {
			p.mu.Unlock()
			return nil, errNoContainer
		}
		if call := p.starting[orgID]; call != nil {
			p.mu.Unlock()
			select {
			case <-call.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if call.err != nil {
				return nil, call.err
			}
			p.mu.Lock()
			continue
		}
		if n := len(p.running) + len(p.starting); n >= p.cfg.MaxContainers {
			p.mu.Unlock()
			return nil, fmt.Errorf("%w: %d organizations already have a browser container running (limit %d); a container stops %s after its last live session",
				ErrBusy, n, p.cfg.MaxContainers, p.cfg.IdleStop)
		}
		call := &startCall{done: make(chan struct{})}
		p.starting[orgID] = call
		p.mu.Unlock()

		// 启动过程脱离调用方 ctx，避免中途取消残留孤儿容器。
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), startTimeout)
		c, err := p.start(sctx, orgID)
		cancel()

		p.mu.Lock()
		delete(p.starting, orgID)
		if err == nil {
			p.running[orgID] = c
		}
		call.err = err
		close(call.done)
		if err != nil {
			p.mu.Unlock()
			return nil, err
		}
	}
}

func (p *pool) release(c *orgContainer) {
	p.mu.Lock()
	c.users--
	c.lastUsed = time.Now()
	p.mu.Unlock()
}

// dropLocked 需持有 p.mu；从池中摘除容器并停用中继与空闲连接。
func (p *pool) dropLocked(c *orgContainer) {
	if p.running[c.orgID] == c {
		delete(p.running, c.orgID)
	}
	if c.stopRelay != nil {
		c.stopRelay()
	}
	c.client.closeIdle()
}

func (p *pool) hasContainer(orgID int64) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	c := p.running[orgID]
	return c != nil && !c.gone.Load()
}

func (p *pool) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.running)
}

// start 创建组织浏览器容器，在非 strict 模式下先以特权执行 block 封禁宿主机与元数据网段，再挂载网桥中继并等待就绪。
func (p *pool) start(ctx context.Context, orgID int64) (*orgContainer, error) {
	code, err := p.codeDigest()
	if err != nil {
		return nil, unavailable(err)
	}
	arch, err := p.engine.ImageArch(ctx, Image)
	if err != nil {
		return nil, unavailable(err)
	}
	helper, err := p.cfg.Helper(arch)
	if err != nil {
		return nil, unavailable(err)
	}
	token := newToken()
	pids := p.cfg.PidsLimit
	strict, err := p.strict(ctx, orgID)
	if err != nil {
		return nil, unavailable(fmt.Errorf("read the egress policy: %w", err))
	}
	netMode := containerNetwork
	if strict {
		netMode = "none"
	}
	env := []string{"BROWSER_TOKEN=" + token, "BROWSER_LISTEN_ADDR=" + serviceAddr}
	if p.cfg.ServeBridgeConn != nil {
		env = append(env, "BROWSER_BRIDGE_ADDR="+bridgeRelayAddr)
	}
	id, err := p.engine.RunService(ctx, docker.ServiceSpec{
		Name:       p.name(orgID),
		Image:      Image,
		Cmd:        []string{"node", serviceMount + "/server.mjs"},
		WorkingDir: serviceMount,
		Env:        env,
		Labels: map[string]string{
			labelRole:     containerRole,
			labelInstance: p.instance,
			labelOrg:      strconv.FormatInt(orgID, 10),
			labelCode:     code,
			labelStrict:   strconv.FormatBool(strict),
		},
		Binds:       []docker.BindMount{{Source: p.cfg.ServiceDir, Target: serviceMount, ReadOnly: true}},
		Files:       []docker.File{{Path: helperPath, Mode: 0o755, Data: helper}},
		Network:     netMode,
		NetworkRole: containerRole,
		Limits:      docker.Limits{NanoCPUs: p.cfg.NanoCPUs, MemoryBytes: p.cfg.MemoryBytes, PidsLimit: pids},
		ShmBytes:    p.cfg.ShmBytes,
	})
	if err != nil {
		return nil, unavailable(err)
	}
	fail := func(err error) (*orgContainer, error) {
		_ = p.engine.RemoveContainer(ctx, id)
		return nil, unavailable(err)
	}
	if !strict {
		if err := p.engine.Block(ctx, id, Image, helper, docker.HostAddrs()); err != nil {
			return fail(fmt.Errorf("keep the browser container off the host's network: %w", err))
		}
	}
	c := p.connect(orgID, id, token)
	if err := p.attachBridgeRelay(ctx, c); err != nil {
		return fail(fmt.Errorf("start browser bridge relay: %w", err))
	}
	if err := c.client.waitReady(ctx, readyTimeout); err != nil {
		if c.stopRelay != nil {
			c.stopRelay()
		}
		return fail(fmt.Errorf("browser container did not become ready: %w", err))
	}
	slog.Info("started browser container", "organization_id", orgID, "container", shortID(id), "strict", strict)
	return c, nil
}

func (p *pool) strict(ctx context.Context, orgID int64) (bool, error) {
	if p.cfg.BridgePolicy == nil {
		return false, nil
	}
	_, strict, err := p.cfg.BridgePolicy(ctx, orgID)
	return strict, err
}

func (p *pool) attachBridgeRelay(ctx context.Context, c *orgContainer) error {
	if p.cfg.ServeBridgeConn == nil {
		return nil
	}
	relayConn, err := p.engine.DialExec(ctx, c.id, helperPath, "bridge-relay", bridgeRelayAddr)
	if err != nil {
		return err
	}
	if err := dialer.WaitRelayReady(ctx, relayConn, 10*time.Second); err != nil {
		_ = relayConn.Close()
		return err
	}
	rctx, cancel := context.WithCancel(context.Background())
	serve := p.cfg.ServeBridgeConn
	orgID := c.orgID
	go func() {
		defer relayConn.Close()
		_ = dialer.ServeRelayHost(rctx, relayConn, func(sc context.Context, stream net.Conn) {
			serve(sc, orgID, stream)
		})
	}()
	c.stopRelay = func() {
		cancel()
		_ = relayConn.Close()
	}
	return nil
}

func (p *pool) connect(orgID int64, id, token string) *orgContainer {
	c := &orgContainer{orgID: orgID, id: id, since: time.Now()}
	c.dial = func(ctx context.Context) (net.Conn, error) {
		conn, err := p.engine.DialExec(ctx, id, helperPath, "dial", serviceAddr)
		if errors.Is(err, docker.ErrContainerGone) {
			c.gone.Store(true)
		}
		return conn, err
	}
	c.client = newClient(c.dial, token)
	return c
}

// recheck 在 ErrUnavailable 时清空空闲连接并重拨一次以确认容器是否已退出（避免复用失效空闲连接仅读到 EOF）。
func (c *orgContainer) recheck(ctx context.Context, err error) {
	if !errors.Is(err, ErrUnavailable) || c.gone.Load() {
		return
	}
	c.client.closeIdle()
	if conn, err := c.dial(ctx); err == nil {
		conn.Close()
	}
}

func (p *pool) codeDigest() (string, error) {
	entries, err := os.ReadDir(p.cfg.ServiceDir)
	if err == nil && !slices.ContainsFunc(entries, func(e os.DirEntry) bool { return e.Name() == "server.mjs" }) {
		err = os.ErrNotExist
	}
	if err != nil {
		return "", fmt.Errorf("browser service code is missing at %s (make browser-ready): %w", p.cfg.ServiceDir, err)
	}
	h := sha256.New()
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(p.cfg.ServiceDir, e.Name()))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\x00%d\x00", e.Name(), len(b))
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// sweep 对账容器状态并列出各组织热态会话，清理持续空载达到 IdleStop 的容器。
func (p *pool) sweep(ctx context.Context) (loaded map[int64][]string, unknown map[int64]bool) {
	p.reconcileDocker(ctx)
	p.mu.Lock()
	cs := make([]*orgContainer, 0, len(p.running))
	for _, c := range p.running {
		cs = append(cs, c)
	}
	p.mu.Unlock()

	loaded, unknown = map[int64][]string{}, map[int64]bool{}
	var idle []*orgContainer
	for _, c := range cs {
		listedAt := time.Now()
		handles, err := c.client.ListSessions(ctx)
		if err != nil {
			c.recheck(ctx, err)
			if c.gone.Load() {
				p.mu.Lock()
				p.dropLocked(c)
				p.mu.Unlock()
			} else {
				unknown[c.orgID] = true
				slog.Debug("list browser contexts failed", "organization_id", c.orgID, "err", err)
			}
			continue
		}
		loaded[c.orgID] = handles
		p.mu.Lock()
		switch {
		case len(handles) > 0 || c.users > 0 || c.lastUsed.After(listedAt):
			c.emptySince = time.Time{}
		case c.emptySince.IsZero():
			c.emptySince = listedAt
		case listedAt.Sub(c.emptySince) >= p.cfg.IdleStop && p.running[c.orgID] == c:
			p.dropLocked(c)
			idle = append(idle, c)
		}
		p.mu.Unlock()
	}
	for _, c := range idle {
		if err := p.engine.RemoveContainer(ctx, c.id); err != nil {
			slog.Warn("remove idle browser container failed", "organization_id", c.orgID, "err", err)
			continue
		}
		slog.Info("stopped idle browser container", "organization_id", c.orgID)
	}
	return loaded, unknown
}

// reconcileDocker 对照本实例容器：接管代码摘要一致的运行中遗留容器，删除代码过时或已停止容器。
func (p *pool) reconcileDocker(ctx context.Context) {
	listedAt := time.Now()
	list, err := p.engine.ListContainers(ctx, p.labels())
	if err != nil {
		slog.Debug("list browser containers failed", "err", err)
		return
	}
	code, _ := p.codeDigest()
	var remove, adopt []docker.ServiceContainer
	listed := map[string]bool{}
	p.mu.Lock()
	for _, ctr := range list {
		listed[ctr.ID] = true
		orgID, _ := strconv.ParseInt(ctr.Labels[labelOrg], 10, 64)
		c := p.running[orgID]
		switch {
		case p.starting[orgID] != nil:
		case c != nil && c.id == ctr.ID && ctr.Running:
		case c != nil && c.id == ctr.ID:
			p.dropLocked(c)
			remove = append(remove, ctr)
		case c == nil && orgID > 0 && ctr.Running && code != "" && ctr.Labels[labelCode] == code:
			adopt = append(adopt, ctr)
		default:
			remove = append(remove, ctr)
		}
	}
	for _, c := range p.running {
		if !listed[c.id] && c.since.Before(listedAt) {
			p.dropLocked(c)
		}
	}
	p.mu.Unlock()

	for _, ctr := range adopt {
		if !p.adopt(ctx, ctr) {
			remove = append(remove, ctr)
		}
	}
	for _, ctr := range remove {
		if err := p.engine.RemoveContainer(ctx, ctr.ID); err != nil {
			slog.Warn("remove stray browser container failed", "container", shortID(ctr.ID), "err", err)
		}
	}
}

// adopt 从既有运行中容器的环境变量读取令牌并校验连通后纳入池中管理；网络模式与组织现行 strict 策略不符的不接管。
func (p *pool) adopt(ctx context.Context, ctr docker.ServiceContainer) bool {
	orgID, _ := strconv.ParseInt(ctr.Labels[labelOrg], 10, 64)
	if strict, err := p.strict(ctx, orgID); err != nil || ctr.Labels[labelStrict] != strconv.FormatBool(strict) {
		return false
	}
	env, err := p.engine.ContainerEnv(ctx, ctr.ID)
	if err != nil {
		return false
	}
	token := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "BROWSER_TOKEN="); ok {
			token = v
		}
	}
	if token == "" {
		return false
	}
	c := p.connect(orgID, ctr.ID, token)
	if _, err := c.client.ListSessions(ctx); err != nil {
		return false
	}
	if err := p.attachBridgeRelay(ctx, c); err != nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.running[orgID] != nil || p.starting[orgID] != nil {
		if c.stopRelay != nil {
			c.stopRelay()
		}
		return false
	}
	p.running[orgID] = c
	slog.Info("adopted browser container", "organization_id", orgID, "container", shortID(ctr.ID))
	return true
}

// remove 删除组织容器；正在启动的先等它启动完，免得组织删除或网桥策略变更之后它照旧入池。
func (p *pool) remove(ctx context.Context, orgID int64) {
	p.mu.Lock()
	for call := p.starting[orgID]; call != nil; call = p.starting[orgID] {
		p.mu.Unlock()
		select {
		case <-call.done:
		case <-ctx.Done():
			return
		}
		p.mu.Lock()
	}
	c := p.running[orgID]
	if c != nil {
		p.dropLocked(c)
	}
	p.mu.Unlock()
	if c == nil {
		return
	}
	if err := p.engine.RemoveContainer(ctx, c.id); err != nil {
		slog.Warn("remove browser container of a deleted organization failed", "organization_id", orgID, "err", err)
	}
}

func (p *pool) health(ctx context.Context) error {
	if _, err := p.codeDigest(); err != nil {
		return err
	}
	if _, err := p.engine.ImageArch(ctx, Image); err != nil {
		if errors.Is(err, docker.ErrImageNotFound) {
			return fmt.Errorf("image %s is not available locally (make sandbox-image)", Image)
		}
		return err
	}
	return nil
}

func unavailable(err error) error {
	if errors.Is(err, ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %v", ErrUnavailable, err)
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
