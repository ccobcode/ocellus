package plugin

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb/pgdbtest"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// 这里的测试在 TEST_DATABASE_URL 的服务器上独占一个新建的库（测试结束删掉）：流水的投递与领域反应会处理库里全部的待投递行，不能碰
// 别的包并行使用的共用库。
func TestMain(m *testing.M) { os.Exit(pgdbtest.Main(m, "plugin", nil)) }

type stubToolEnv struct {
	rt.ToolEnv
	sessionID   int64
	workspaceID int64
	outputLimit int
	mu          sync.Mutex
	streamed    []string
}

func (s *stubToolEnv) SessionID() int64   { return s.sessionID }
func (s *stubToolEnv) WorkspaceID() int64 { return s.workspaceID }
func (s *stubToolEnv) OutputLimit() int   { return s.outputLimit }
func (s *stubToolEnv) PublishOutput(_ context.Context, out string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.streamed = append(s.streamed, out)
}

func (s *stubToolEnv) snapshots() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, len(s.streamed))
	copy(out, s.streamed)
	return out
}

type stubRunner struct {
	images map[string]bool
	runFn  func(ctx context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error)
}

func (r *stubRunner) LocalImageTags(context.Context) (map[string]bool, error) {
	return r.images, nil
}
func (r *stubRunner) HasImage(_ context.Context, ref string) (bool, error) {
	return r.images[ref], nil
}
func (r *stubRunner) ImageArch(context.Context, string) (string, error)              { return "amd64", nil }
func (r *stubRunner) CleanupByLabel(context.Context, map[string]string) (int, error) { return 0, nil }
func (r *stubRunner) RunOnce(ctx context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
	return r.runFn(ctx, spec, onChunk)
}

// motiveBatch 是 Motive 的替身收到的一批（测试只解它关心的字段）。
type motiveBatch struct {
	Org   int64
	Items []struct {
		Op     string `json:"op"`
		NodeID string `json:"node_id"`
	} `json:"items"`
	Signals []struct {
		Kind   string `json:"kind"`
		NodeID string `json:"node_id"`
	} `json:"signals"`
}

// harness 是会话工具的整套装配：真实的 PostgreSQL 与全部领域 Service（经 wiring，同组装根），可选地带上流水的投递（Motive 是进程内
// 的替身路由，领域反应是真的）。
type harness struct {
	db  *sql.DB
	svc *wiring.Services
	p   *Plugin

	mu      sync.Mutex
	batches []motiveBatch
}

type harnessOptions struct {
	// home 是运行时目录（Expkit 规则在它下面）；空时用临时目录。
	home    string
	runner  expkit.Runner
	engine  browser.Engine
	browser browser.Config
	// deliver 为真时跑流水的投递；motiveDelay 是 Motive 的替身回答每批之前的停顿。
	deliver     bool
	motiveDelay time.Duration
}

func newHarness(t *testing.T, o harnessOptions) *harness {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL plugin test")
	}
	ctx := context.Background()
	db, err := pgdb.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	h := &harness{db: db}
	plugins := http.NewServeMux()
	plugins.HandleFunc("POST /plugins/motive/workspaces/{id}/ocellus-batch", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(o.motiveDelay)
		b := motiveBatch{}
		b.Org, _ = strconv.ParseInt(r.PathValue("id"), 10, 64)
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(r.Body)
		if err := json.Unmarshal(buf.Bytes(), &b); err != nil {
			t.Errorf("decode the motive batch: %v", err)
		}
		h.mu.Lock()
		h.batches = append(h.batches, b)
		h.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 200, "data": map[string]any{"applied": len(b.Items), "signaled": len(b.Signals)}})
	})
	hub := rt.NewChangesHub()
	t.Cleanup(hub.Close)
	deliverer := hook.NewDeliverer(journal.NewQueue(db), hub)
	dockerClient := docker.NewClient("")
	if o.home == "" {
		o.home = t.TempDir()
	}
	var engine browser.Engine = dockerClient
	if o.engine != nil {
		engine = o.engine
	}
	h.svc = wiring.NewServices(wiring.Infra{
		DB:               db,
		Deliverer:        deliverer,
		Docker:           dockerClient,
		ExpkitRunner:     o.runner,
		Home:             o.home,
		ExpkitExportHost: "127.0.0.1",
		Browser:          o.browser,
		BrowserEngine:    engine,
	})
	h.p = New(Deps{Services: h.svc, Motive: deliverer})
	if o.deliver {
		runCtx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		wg.Go(func() {
			deliverer.Run(runCtx, hook.NewMotiveSync(h.svc.MotiveReaders(), func() http.Handler { return plugins }), h.svc.Reactions(noWorkspaces{}))
		})
		t.Cleanup(func() { cancel(); wg.Wait() })
		// Motive 的投递协程跑起来了：一个组织的第一行投到了替身那里。
		warm := h.org(t, "warm")
		if _, err := h.svc.Assets.Admit(ctx, journal.User("admin"), asset.AdmitInput{OrganizationID: warm.ID,
			Target: asset.HostRef{Key: fmt.Sprintf("warm-%d.test", time.Now().UnixNano())}, Origin: journal.OriginRegister}); err != nil {
			t.Fatal(err)
		}
		for deadline := time.Now().Add(10 * time.Second); len(h.motive(warm.ID)) == 0; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the motive delivery did not start")
			}
		}
	}
	return h
}

// noWorkspaces 是测试里的运行时工作空间回收（没有运行时）。
type noWorkspaces struct{}

func (noWorkspaces) WorkspaceDeleted(int64)              {}
func (noWorkspaces) EgressChanged(context.Context) error { return nil }

// org 建一个测试独占的组织。
func (h *harness) org(t *testing.T, name string) organization.Organization {
	t.Helper()
	o, err := h.svc.Organizations.Create(context.Background(), journal.User("admin"), fmt.Sprintf("%s-%d", name, time.Now().UnixNano()), "")
	if err != nil {
		t.Fatalf("create organization: %v", err)
	}
	return o
}

// motive 是 Motive 的替身至此为组织收到的批。
func (h *harness) motive(org int64) []motiveBatch {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []motiveBatch
	for _, b := range h.batches {
		if b.Org == org {
			out = append(out, b)
		}
	}
	return out
}

// projected 报告组织已收到 node 的一条投影（op）。
func (h *harness) projected(org int64, op, node string) bool {
	for _, b := range h.motive(org) {
		for _, it := range b.Items {
			if it.Op == op && it.NodeID == node {
				return true
			}
		}
	}
	return false
}

// signaled 报告组织已收到 node 的一个信号（kind）。
func (h *harness) signaled(org int64, kind, node string) bool {
	for _, b := range h.motive(org) {
		for _, s := range b.Signals {
			if s.Kind == kind && s.NodeID == node {
				return true
			}
		}
	}
	return false
}

// entries 是流水里组织（0 为全局）一种实体的条目，按编号。
func (h *harness) entries(t *testing.T, org int64, kind journal.Kind, id int64) []journal.Committed {
	t.Helper()
	out, err := h.svc.Journal.Entries(context.Background(), journal.Query{OrganizationID: org, Kind: kind, EntityID: journal.ID(id), Limit: 1000})
	if err != nil {
		t.Fatalf("read journal: %v", err)
	}
	return out
}

// call 调一个工具，回答它的输出。
func call(t *testing.T, tool rt.ToolDef, env rt.ToolEnv, in any) rt.ToolResult {
	t.Helper()
	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	return tool.Call(context.Background(), env, raw)
}
