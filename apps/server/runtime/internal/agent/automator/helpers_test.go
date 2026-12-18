package automator_test

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// 轮询的闭包里反复调 rawDB 不能每次新开一个连接池 (每个池都占着库的连接, 到测试结束才关).
func TestRawDBIsOneConnectionPoolPerTest(t *testing.T) {
	first := rawDB(t)
	for i := 0; i < 50; i++ {
		if rawDB(t) != first {
			t.Fatal("同一个测试里 rawDB 应返回同一个连接池")
		}
	}
}

// probe 是测试用的 Plugin: 一个 worker Role, 一个 Automator (id 是 <name>:flow, roles 里有 worker), 规则与 hook 由测试给.
type probe struct {
	name  string
	rules []automator.Rule
	hooks []hook.Hook
}

func (p probe) ID() string { return p.name }

func (p probe) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "worker", Prompt: "I work"})
	r.AddAutomator(automator.Automator{ID: "flow", Roles: []string{r.RoleName("worker")}, Rules: p.rules, Hooks: p.hooks})
	return nil
}

// rawDB 给测试开一个直连这个测试的库 (dbSchema) 的连接池, 同生产的池 (同一个测试里重复调用拿到同一个, 测试结束关掉):
// 在轮询的闭包里反复调用也不会每次新开一个池.
func rawDB(t *testing.T) *sql.DB {
	t.Helper()
	if v, ok := rawDBs.Load(t); ok {
		return v.(*sql.DB)
	}
	db, err := sqldb.Open(context.Background(), storetest.URL(t), dbSchema(t))
	if err != nil {
		t.Fatal(err)
	}
	rawDBs.Store(t, db)
	t.Cleanup(func() { rawDBs.Delete(t); db.Close() })
	return db
}

var rawDBs sync.Map

// dbSchema 是这个测试的库 (测试独占的 schema, 见 storetest.Schema): setup 的 store, rawDB 与 openFaultDB 都开在它上面, 同一个测试里重复调用拿到同一个.
func dbSchema(t *testing.T) string {
	t.Helper()
	if v, ok := dbSchemas.Load(t); ok {
		return v.(string)
	}
	s := storetest.Schema(t)
	dbSchemas.Store(t, s)
	t.Cleanup(func() { dbSchemas.Delete(t) })
	return s
}

var dbSchemas sync.Map

func start(t *testing.T, st *store.Store, p plugin.Plugin) (*harness.Harness, *automator.Engine) {
	t.Helper()
	return startWith(t, st, p, nil)
}

// startWith 同 start, 在 Start 之前让测试改引擎的装配 (如 LookupWorkspace).
func startWith(t *testing.T, st *store.Store, p plugin.Plugin, configure func(*automator.Engine)) (*harness.Harness, *automator.Engine) {
	t.Helper()
	return startModel(t, st, fakeModel{}, p, configure)
}

// startModel 同 startWith, 模型由测试给.
func startModel(t *testing.T, st *store.Store, m harness.ModelPort, p plugin.Plugin, configure func(*automator.Engine)) (*harness.Harness, *automator.Engine) {
	t.Helper()
	h, eng := newStackWith(t, st, m, p)
	if configure != nil {
		configure(eng)
	}
	if err := eng.Register(); err != nil {
		t.Fatal(err)
	}
	retired, err := eng.RetiredSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Recover(context.Background(), retired); err != nil {
		t.Fatal(err)
	}
	if err := eng.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	return h, eng
}

// ensureTeam 确保工作空间里存在 Automator 的团队并返回其视图 (Teams 物化全部可用团队, 不排 wake 事件).
func ensureTeam(t *testing.T, eng *automator.Engine, workspaceID int64, automatorID string) automator.TeamView {
	t.Helper()
	teams, err := eng.Teams(context.Background(), workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range teams {
		if v.AutomatorID == automatorID {
			return v
		}
	}
	t.Fatalf("workspace %d has no team of %s: %+v", workspaceID, automatorID, teams)
	return automator.TeamView{}
}

// turnOn 确保工作空间里存在 Automator 的团队并排一条 wake 事件 (便于依赖初始触发的测试), 返回团队视图.
func turnOn(t *testing.T, eng *automator.Engine, workspaceID int64, automatorID string) automator.TeamView {
	t.Helper()
	ctx := context.Background()
	v := ensureTeam(t, eng, workspaceID, automatorID)
	if err := eng.Wake(ctx, automatorID, workspaceID, v.ID); err != nil {
		t.Fatal(err)
	}
	return v
}

// teamOf 读工作空间里 Automator 的第一个团队 (直接读 runstore).
func teamOf(t *testing.T, st *store.Store, workspaceID int64, automatorID string) *runstore.Team {
	t.Helper()
	list, err := runstore.New(st).WorkspaceAutomatorTeams(context.Background(), workspaceID, automatorID)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) == 0 {
		t.Fatalf("workspace %d has no team for %s", workspaceID, automatorID)
	}
	return list[0]
}

// labelSession 是团队名下标签对应的会话 (没有为 0).
func labelSession(t *testing.T, st *store.Store, teamID int64, label string) int64 {
	t.Helper()
	id, _, err := runstore.New(st).SessionOfLabel(context.Background(), teamID, label)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// ownedSession 直接建一个属于团队的顶层会话 (同 start_session 的落库, 不经规则): 测试在引擎之外摆出现场.
func ownedSession(t *testing.T, h *harness.Harness, teamID, workspaceID int64, label, role, input string) int64 {
	t.Helper()
	s, err := h.CreateSession(context.Background(), harness.CreateParams{WorkspaceID: workspaceID, Role: role, Input: input,
		OnCreate: func(ctx context.Context, tx *store.Store, s *session.Session) error {
			return runstore.New(tx).AddTeamSession(ctx, teamID, s.ID, label, false)
		}})
	if err != nil {
		t.Fatal(err)
	}
	return s.ID
}

// blockModel: 模型调用一直卡住(遵守 ctx), 让会话停在"执行中".
type blockModel struct{}

func (blockModel) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Model: "fake", Window: 200_000}, nil
}

func (blockModel) Fallback(context.Context, loop.Profile, error, int) (loop.Profile, string, bool) {
	return loop.Profile{}, "", false
}

func (blockModel) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	<-ctx.Done()
	return loop.Reply{}, ctx.Err()
}

// errNoTitle 是测试模型对宿主起会话标题的单轮调用的回答: 会话一轮自然结束后后台都会起一次标题, 测试模型一律回这个错,
// 会话的标题保持动作给的, 也不记用量.
var errNoTitle = errors.New("test models do not write titles")

// titleRequest 认出起会话标题的单轮调用: 系统提示只有一段起标题的说明 (harness 的 titlePrompt).
func titleRequest(req loop.Request) bool {
	return len(req.System) == 1 && strings.HasPrefix(req.System[0], "Write a short, specific title")
}

// waitCh 等一个信号, 15 秒没来就让测试失败 (不无限等下去).
func waitCh[T any](t testing.TB, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(15 * time.Second):
		t.Fatal("等信号超时 (15s)")
		var zero T
		return zero
	}
}

// actions 是返回固定动作的规则动作.
func actions(as ...automator.Action) func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
	return func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) { return as, nil }
}

// counting 是只数调用次数的规则动作: 每次调用给 n 加 1, 不返回动作.
func counting(n *atomic.Int32) func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
	return func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
		n.Add(1)
		return nil, nil
	}
}

// roundsDone 是会话已经结束了几轮: 进行中的那一轮 (在执行或挂起) 不算.
func roundsDone(s *session.Session) int {
	if s.InRound() {
		return s.Round - 1
	}
	return s.Round
}
