// Package wiring 装配 Ocellus 各领域 Service，跨领域端口适配器与共用读视图。
package wiring

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/netip"
	"sync"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/notification"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/survey"
)

// Forms 抽象规则编写工作空间内的表单会话接口，供 asset 与 expkit 共用。
type Forms interface {
	StartForm(ctx context.Context, workspaceID int64, role, input string) (int64, error)
	StopSession(ctx context.Context, sessionID int64) error
	ArchiveSession(ctx context.Context, sessionID int64) error
	FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error)
}

// Infra 聚合装配各领域 Service 所需的进程资源与配置。
type Infra struct {
	DB        *sql.DB
	Deliverer *hook.Deliverer
	Docker    *docker.Client
	// CDN 为新建 IP 主机提供 CDN 分类；为 nil 时使用 cdncheck 内置网段。
	CDN                                                        func(netip.Addr) (kind, provider string)
	Forms                                                      Forms
	ExpkitRunner                                               expkit.Runner
	Home, ExpkitRulesDir, ExpkitExportHost, ExpkitExportDomain string
	BridgeListenAddr                                           string
	Browser                                                    browser.Config
	BrowserEngine                                              browser.Engine
	// Sealer 加解密通知渠道的服务凭据。
	Sealer notification.Sealer
}

// Services 持有已装配的各领域 Service；跨领域适配器在调用期解引用字段以解开双向依赖。
type Services struct {
	Journal       *journal.Writer
	Organizations *organization.Service
	Assets        *asset.Service
	Resources     *resource.Service
	Findings      *finding.Service
	Nodes         *node.Service
	Surveys       *survey.Service
	Probes        *probe.Service
	Bridges       *bridge.Service
	Expkit        *expkit.Service
	Browser       *browser.Service
	Notifications *notification.Service
}

// NewServices 按依赖顺序装配全部领域 Service（organization 置后以挂载各删除参与方），不启动后台循环。
func NewServices(in Infra) *Services {
	s := &Services{}
	db := in.DB
	w := NewJournal(db, in.Deliverer)
	s.Journal = w

	s.Assets = asset.NewService(db, w, asset.Ports{
		Exclusions:      orgPorts{s},
		Organizations:   orgPorts{s},
		Merge:           []asset.MergeParticipant{resourceMerge{s}, surveyMerge{s}, nodeMerge{s}, findingMerge{s}, expkitMerge{s}},
		HostLeaving:     []asset.HostLeavingParticipant{surveyLeaving{s}, probeLeaving{s}},
		AssetDeletion:   []asset.AssetDeletionParticipant{findingAssets{s}, expkitAssets{s}},
		NetworkDeletion: []asset.NetworkDeletionParticipant{nodeNetworkDeletion{s}},
		Forms:           in.Forms,
		CDN:             in.CDN,
	})
	s.Resources = resource.NewService(db, w, resource.Deps{
		Organizations:     orgPorts{s},
		Hosts:             resourceHosts{s},
		Networks:          resourceNetworks{s},
		MergeParticipants: []resource.MergeParticipant{probeResourceMerge{s}, bridgeResourceMerge{s}},
	})

	var runner expkit.Runner = in.Docker
	if in.ExpkitRunner != nil {
		runner = in.ExpkitRunner
	}
	s.Findings = finding.NewService(db, w, finding.Deps{Organizations: orgPorts{s}, Assets: findingRefs{s}, Rules: expkitRules{s}})

	s.Bridges = bridge.NewService(db, w, bridgeResolver{s}, in.BridgeListenAddr, bridge.Ports{
		Directory:  bridgeDirectory{s},
		Topology:   bridgeTopology{s},
		Exclusions: orgPorts{s},
		Facts:      in.Deliverer,
	})
	s.Nodes = node.NewService(db, w, nodeNetworks{s}, s.Bridges.Hub())

	s.Surveys = survey.NewService(db, w, surveyAssetsTx{s}, orgPorts{s}, orgPorts{s}, surveyRoutes{s})

	s.Probes = probe.NewService(db, probeTopology{s}, w, probe.Ports{
		Resources:     probeResources{s},
		Assets:        probeAssets{s},
		Surveys:       probeSurveys{s},
		Routes:        probeRoutes{s},
		Organizations: orgPorts{s},
	})

	// 浏览器与 Expkit 规则容器共用出网中继：校验网桥可用性，拨号前后按组织排除规则拦截目标。
	containerRelay := browser.NewRelay(orgPorts{s}, browserBridges{s})
	s.Expkit = expkit.NewService(expkit.Config{
		RuntimeDir: in.Home, BundledRulesDir: in.ExpkitRulesDir, ExportHost: in.ExpkitExportHost, ExportDomain: in.ExpkitExportDomain,
		Runner: runner, HelperBin: rt.WorkspaceHelper, ServeBridgeConn: containerRelay,
	}, db, w, expkit.Ports{Organizations: orgPorts{s}, Bridges: expkitBridges{s}, Forms: in.Forms, Findings: s.Findings, Assets: s.Assets})

	browserCfg := in.Browser
	browserCfg.ServeBridgeConn = containerRelay
	browserCfg.BridgePolicy = bridgePolicy{s}.Policy
	s.Browser = browser.NewService(db, in.BrowserEngine, browserCfg, orgPorts{s}, browserBridges{s}, w)

	var facts notification.Facts
	if in.Deliverer != nil {
		facts = in.Deliverer
	}
	s.Notifications = notification.NewService(db, w, in.Sealer, facts)

	s.Organizations = organization.NewService(db, w, []organization.DeletionParticipant{
		s.Surveys, s.Probes, s.Bridges, s.Resources, s.Findings, nodeOrgDeletion{s}, s.Assets,
	})
	return s
}

// NewJournal 构造挂载 Motive 与领域反应路由的流水写入器；deliverer 为 nil 时仅落库。
func NewJournal(db *sql.DB, deliverer *hook.Deliverer) *journal.Writer {
	routes := hook.Routes(hostMembership{})
	if deliverer == nil {
		return journal.NewWriter(db, routes, nil)
	}
	return journal.NewWriter(db, routes, deliverer)
}

type hostMembership struct{}

func (hostMembership) HostOrganizationsTx(ctx context.Context, tx *journal.Tx, hostIDs []int64) (map[int64][]int64, error) {
	return asset.HostOrganizationsTx(ctx, tx, hostIDs)
}

// Run 在启动期规整资源地址与平面后并行运行测绘，探针，网桥连接池，浏览器与通知投递后台循环直至 ctx 结束。
func (s *Services) Run(ctx context.Context) {
	if n, err := s.Resources.ReconcileAddresses(ctx, journal.System("startup")); err != nil && ctx.Err() == nil {
		slog.Warn("reconcile the addresses of resources failed", "normalized", n, "err", err)
	}
	if n, err := s.Resources.ReconcileNetworks(ctx, journal.System("startup")); err != nil && ctx.Err() == nil {
		slog.Warn("reconcile the networks of resources failed", "resolved", n, "err", err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { s.Surveys.Run(ctx) })
	wg.Go(func() { s.Probes.RunMaintenance(ctx) })
	wg.Go(func() { s.Bridges.RunPoolJanitor(ctx) })
	wg.Go(func() { s.Browser.Run(ctx) })
	wg.Go(func() { s.Notifications.Run(ctx) })
	wg.Wait()
}

func (s *Services) MotiveReaders() hook.MotiveReaders {
	return hook.MotiveReaders{
		Hosts:         s.Assets,
		Resources:     s.Resources,
		Findings:      s.Findings,
		Surveys:       s.Surveys,
		Organizations: s.Organizations,
		Probes:        s.Probes,
	}
}

func (s *Services) Reactions(workspaces hook.ReactionWorkspaces) hook.ReactionDeps {
	return hook.ReactionDeps{
		Nodes:         s.Nodes,
		Bridges:       s.Bridges,
		Surveys:       s.Surveys,
		Probes:        s.Probes,
		Browser:       s.Browser,
		Fingerprints:  s.Assets,
		Expkit:        s.Expkit,
		Workspaces:    workspaces,
		Organizations: s.Organizations,
		Notifications: findingNotices{s},
	}
}

// RuntimeForms 延迟绑定运行时门面（rt.Open 之后通过 Bind 注入），绑定前调用返回 errRuntimeNotReady。
type RuntimeForms struct {
	mu   sync.RWMutex
	host *rt.Host
}

func (f *RuntimeForms) Bind(h *rt.Host) {
	f.mu.Lock()
	f.host = h
	f.mu.Unlock()
}

func (f *RuntimeForms) runtime() (*rt.Host, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.host == nil {
		return nil, errRuntimeNotReady
	}
	return f.host, nil
}

func (f *RuntimeForms) StartForm(ctx context.Context, workspaceID int64, role, input string) (int64, error) {
	h, err := f.runtime()
	if err != nil {
		return 0, err
	}
	form, err := h.StartForm(ctx, workspaceID, role, input)
	if err != nil {
		return 0, err
	}
	return form.SessionID, nil
}

func (f *RuntimeForms) StopSession(ctx context.Context, sessionID int64) error {
	h, err := f.runtime()
	if err != nil {
		return err
	}
	return h.StopSession(ctx, sessionID)
}

func (f *RuntimeForms) ArchiveSession(ctx context.Context, sessionID int64) error {
	h, err := f.runtime()
	if err != nil {
		return err
	}
	return h.ArchiveSession(ctx, sessionID)
}

func (f *RuntimeForms) FormSnapshot(ctx context.Context, sessionID int64) ([]json.RawMessage, error) {
	h, err := f.runtime()
	if err != nil {
		return nil, err
	}
	return h.FormSnapshot(ctx, sessionID)
}
