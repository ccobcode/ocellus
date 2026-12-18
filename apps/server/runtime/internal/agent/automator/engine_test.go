package automator_test

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/agent/webfetch"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

type fakeModel struct{}

func (fakeModel) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Model: "fake", Window: 200_000}, nil
}
func (fakeModel) Fallback(context.Context, loop.Profile, error, int) (loop.Profile, string, bool) {
	return loop.Profile{}, "", false
}
func (fakeModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	return loop.Reply{Stop: "end", Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
}

type noWS struct{}

func (noWS) Root() *fsx.Root                                          { return nil }
func (noWS) Ocellus() *fsx.Root                                       { return nil }
func (noWS) OcellusPath(string) string                                { return "" }
func (noWS) Box() *sandbox.Box                                        { return nil }
func (noWS) Files() fsx.FS                                            { return nil }
func (noWS) Fetch(ctx context.Context, url string) (*web.Page, error) { return web.Get(ctx, url) }

type wsProvider struct{}

func (wsProvider) Open(context.Context, int64) (tool.Workspace, error)         { return noWS{}, nil }
func (wsProvider) Dir(int64) string                                            { return "/tmp/ocellus-test-ws" }
func (wsProvider) Environment(int64) string                                    { return "" }
func (wsProvider) WorkspaceNote(int64) string                                  { return "" }
func (wsProvider) Files(context.Context, int64, bool) (fsx.FS, error)          { return nil, nil }
func (wsProvider) OcellusRoot(context.Context, int64, bool) (*fsx.Root, error) { return nil, nil }
func (wsProvider) OcellusPath(int64, string) string                            { return "" }
func (wsProvider) Reap(context.Context, int64, string) error                   { return nil }

// 最简 Plugin: 两个 Role; 开关打开时建 a, "a 的会话自然结束之后建 b".
type twoRoles struct{}

func (twoRoles) ID() string { return "demo" }
func (twoRoles) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "a", Prompt: "I am a"})
	r.AddRole(role.Role{Name: "b", Prompt: "I am b"})
	r.AddAutomator(automator.Automator{ID: "chain", Rules: []automator.Rule{
		{Name: "begin", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "a", Role: "demo:a", Input: "start"})},
		{
			Name: "a-then-b",
			On:   automator.OnHook(string(hook.Stop)),
			When: func(ev automator.Event) bool { return ev.Info().AgentType == "demo:a" },
			Do: func(ctx context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
				ss, err := s.Session(ctx, ev.Info().SessionID)
				if err != nil {
					return nil, err
				}
				if ss.Status != session.Stopped || ss.EndReason != "natural" {
					return nil, nil
				}
				return []automator.Action{{Type: automator.ActionStartSession, Label: "b", Role: "demo:b", Input: "continue from a"}}, nil
			},
		},
	}})
	return nil
}

// setup 在这个测试的库 (dbSchema) 上开 Agent 的 store: 只给一条连接 (同 storetest.Open), 事务里从连接池另取连接会卡住, 测试能发现.
func setup(t *testing.T) *store.Store {
	t.Helper()
	db, err := sqldb.Open(context.Background(), storetest.URL(t), dbSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func newStack(t *testing.T, st *store.Store) (*harness.Harness, *automator.Engine) {
	return newStackWith(t, st, fakeModel{}, twoRoles{})
}

// builtinRegistry 是登记了内置工具, 文件工具与 WebFetch 的工具表.
func builtinRegistry(t *testing.T) *tool.Registry {
	t.Helper()
	reg := tool.NewRegistry()
	if err := harness.RegisterBuiltins(reg); err != nil {
		t.Fatal(err)
	}
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	if err := webfetch.Register(reg, nil); err != nil {
		t.Fatal(err)
	}
	return reg
}

func newStackWith(t *testing.T, st *store.Store, m harness.ModelPort, plugins ...plugin.Plugin) (*harness.Harness, *automator.Engine) {
	reg := builtinRegistry(t)
	cat, automators, err := plugin.AssembleWith(plugin.Options{}, reg, plugins...)
	if err != nil {
		t.Fatal(err)
	}
	h := harness.New(harness.Deps{Store: st, Tools: reg, Catalog: cat, Model: m, Workspaces: wsProvider{}, Config: harness.DefaultConfig()})
	eng, err := automator.NewEngine(st, h, automators...)
	if err != nil {
		t.Fatal(err)
	}
	return h, eng
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

func countRole(h *harness.Harness, roleName string) (n int, id int64) {
	all, _ := h.Sessions(context.Background(), store.ListFilter{WorkspaceID: 7, TopLevel: true})
	for _, s := range all {
		if s.Role == roleName {
			n++
			id = s.ID
		}
	}
	return
}

// 重启前后流转接得上: a 跑完时引擎没在跑 (Stop 事件与开关打开的事件都已持久化, 进程就结束了), 重启后据事件表续上, 建 b;
// 开关打开的事件里 a 已经建过 (按标签只建一次); 再重启不重复建 b, 开关一直开着.
func TestChainSurvivesRestart(t *testing.T) {
	st := setup(t)
	ctx := context.Background()

	// 进程 1: 开关打开 (switch 事件留在表里), a 由开关建出 (摆出现场, 不经引擎), 跑完时引擎没在跑.
	h1, eng1 := newStack(t, st)
	if err := eng1.Register(); err != nil {
		t.Fatal(err)
	}
	sw := turnOn(t, eng1, 7, "demo:chain")
	a := ownedSession(t, h1, sw.ID, 7, "a", "demo:a", "start")
	waitFor(t, "a 跑完", func() bool { s, _ := h1.Session(ctx, a); return roundsDone(s) == 1 })
	h1.Close(ctx)

	// 进程 2: 重启后据持久化的事件表续上: 开关打开的规则要建的 a 已经建过, 跳过; a 的 Stop 建 b.
	h2, eng2 := newStack(t, st)
	if err := eng2.Register(); err != nil {
		t.Fatal(err)
	}
	if err := h2.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := eng2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "b 被调度", func() bool { n, _ := countRole(h2, "demo:b"); return n == 1 })
	_, bID := countRole(h2, "demo:b")
	waitFor(t, "b 跑完", func() bool { s, _ := h2.Session(ctx, bID); return roundsDone(s) == 1 })
	eng2.Shutdown(ctx)
	h2.Close(ctx)

	// 进程 3: 再次重启, 处理过的事件已经删掉, 不会重复调度; 开关保持原状 (开着).
	h3, eng3 := newStack(t, st)
	if err := eng3.Register(); err != nil {
		t.Fatal(err)
	}
	if err := h3.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := eng3.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { eng3.Shutdown(ctx); h3.Close(ctx) }()
	waitFor(t, "事件表处理空了", func() bool { return countRows(t, rawDB(t), `SELECT count(*) FROM agent_events`) == 0 })
	if n, _ := countRole(h3, "demo:a"); n != 1 {
		t.Fatalf("a 只建一次: %d 个", n)
	}
	if n, _ := countRole(h3, "demo:b"); n != 1 {
		t.Fatalf("重复调度了 b: %d 个", n)
	}
	if teamOf(t, st, 7, "demo:chain").ID != sw.ID {
		t.Fatal("重启之后团队记录保持不变")
	}
	if id := labelSession(t, st, sw.ID, "b"); id != bID {
		t.Fatalf("b 记在团队名下: %d", id)
	}
}
