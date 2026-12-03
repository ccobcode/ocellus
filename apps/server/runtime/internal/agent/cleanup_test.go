package agent

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/plugin"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
)

// 工作空间删除后清理会话与 Workspace: 宿主通知 WorkspaceDeleted 时清理一次; 启动时对照事实, 工作空间已不存在的会话照样清理,
// 目录挪进回收站; 查到的工作空间一个都不存在时整段跳过.

// newModule 装配一个模块; workspaceExists 为空时工作空间都在, 给了就按它回答工作空间在不在 (都不是系统工作空间).
func newModule(t *testing.T, db *sql.DB, home string, workspaceExists func(context.Context, int64) (bool, error)) *Module {
	t.Helper()
	lookup := everyWorkspace
	if workspaceExists != nil {
		lookup = func(ctx context.Context, id int64) (WorkspaceInfo, error) {
			ok, err := workspaceExists(ctx, id)
			return WorkspaceInfo{Exists: ok}, err
		}
	}
	return newModuleLooking(t, db, home, lookup)
}

// newModuleLooking 同 newModule, 工作空间由 lookup 回答.
func newModuleLooking(t *testing.T, db *sql.DB, home string, lookup func(context.Context, int64) (WorkspaceInfo, error)) *Module {
	t.Helper()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: home}
	// 模块级的测试连带看会话透视与工作团队的接线, 跑在开发者模式下 (关着时的行为见 api 包的测试)
	m, err := New(context.Background(), Deps{Source: plugin.NewSource(nil, nil), DB: db, Config: cfg, LookupWorkspace: lookup, Developer: true})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// addSession 在工作空间里放一个顶层会话 (直接写库, 不经模型).
func addSession(t *testing.T, m *Module, workspaceID int64) int64 {
	t.Helper()
	s := &session.Session{WorkspaceID: workspaceID, Role: "agent", Status: session.Stopped}
	if err := m.Store.CreateSession(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

// addDir 建工作空间目录, 里面放一个文件与检查点仓库 (只有 HEAD), 返回工作空间目录.
func addDir(t *testing.T, m *Module, workspaceID int64) string {
	t.Helper()
	dir := m.Workspaces.OcellusDir(workspaceID)
	if err := os.MkdirAll(filepath.Join(dir, layout.Checkpoints), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{"note.txt": "x", filepath.Join(layout.Checkpoints, "HEAD"): "ref: refs/heads/main\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return os.IsNotExist(err)
}

func waitUntil(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

func sessionsOf(m *Module, workspaceID int64) int {
	list, _ := m.Store.Sessions(context.Background(), store.ListFilter{WorkspaceID: workspaceID, TopLevel: true, Limit: 500})
	return len(list)
}

// 宿主通知了 WorkspaceDeleted: 清理该工作空间的会话 (连同子树), Automator 开关 (连同会话归属; 引擎投递完 workspace.deleted 再删) 与 Workspace 目录;
// 别的工作空间不受影响.
func TestAWorkspaceDeletedEventTriggersTheCleanup(t *testing.T) {
	db := openTestDB(t)
	absentContainers(t, db) // 拆沙箱能做完 (容器本来就不在), 之后才删工作空间的配置
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	s7 := addSession(t, m, 7)
	addSession(t, m, 7)
	addSession(t, m, 8)
	dir7, dir8 := addDir(t, m, 7), addDir(t, m, 8)
	runStore := runstore.New(m.Store)
	tm7, err := runStore.EnsureTeam(ctx, runstore.EnsureTeamParams{WorkspaceID: 7, Name: "Flow", AutomatorID: "x:flow"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runStore.EnsureTeam(ctx, runstore.EnsureTeamParams{WorkspaceID: 8, Name: "Flow", AutomatorID: "x:flow"}); err != nil {
		t.Fatal(err)
	}
	if err := runStore.AddTeamSession(ctx, tm7.ID, s7, "w", false); err != nil {
		t.Fatal(err)
	}
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := db.QueryRow(query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	for _, p := range []int64{7, 8} {
		env := "TOKEN=x"
		if err := m.Editor.SaveEnv(ctx, p, &env); err != nil {
			t.Fatal(err)
		}
	}

	m.WorkspaceDeleted(7)
	// 拆完沙箱 (目录挪走) 之后才删工作空间的配置那一行: 等两样都做完
	waitUntil(t, "工作空间 7 的会话, 目录与配置清掉了", func() bool {
		_, own, _ := m.Store.WorkspaceConfig(ctx, 7)
		return sessionsOf(m, 7) == 0 && gone(dir7) && !own
	})
	if found, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(dir7)), "trash", "*", "workspaces", "7", "note.txt")); len(found) != 1 {
		t.Fatalf("删除的工作空间目录应挪进回收站: %v", found)
	}
	if found, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(dir7)), "trash", "*", "workspaces", "7", layout.Checkpoints, "HEAD")); len(found) != 1 {
		t.Fatalf("检查点仓库随工作空间目录一起挪进回收站: %v", found)
	}
	if v7, _ := m.Editor.Env(ctx, 7); v7.Env != nil || len(m.Workspaces.Env.Names(7)) != 0 {
		t.Fatalf("工作空间 7 的环境变量也要删掉: %+v", v7)
	}
	if v8, _ := m.Editor.Env(ctx, 8); v8.Env == nil {
		t.Fatal("别的工作空间的环境变量不受影响")
	}
	waitUntil(t, "工作空间 7 的团队与会话归属也删掉了", func() bool {
		return count(`SELECT count(*) FROM agent_teams WHERE workspace_id=7`)+count(`SELECT count(*) FROM agent_team_sessions WHERE team_id=$1`, tm7.ID) == 0
	})
	if sessionsOf(m, 8) != 1 || gone(dir8) || count(`SELECT count(*) FROM agent_teams WHERE workspace_id=8`) != 1 {
		t.Fatalf("别的工作空间不受影响: 会话 %d, 目录在 %v", sessionsOf(m, 8), !gone(dir8))
	}
}

// 事件漏了 (进程在删除与发布之间崩溃): 启动时取会话, Automator 开关里出现过的工作空间和 Workspace 根目录下的工作空间目录, 工作空间已不存在的清理
// (只有会话的, 只有目录的, 只有开关的都算), 还在的不动.
func TestStartupCleansUpTheWorkspacesThatNoLongerExist(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	m1 := newModule(t, db, root, nil)
	addSession(t, m1, 7)                                                       // 工作空间还在
	addSession(t, m1, 8)                                                       // 工作空间已删: 会话与目录
	addSession(t, m1, 9)                                                       // 工作空间已删: 只有会话
	dir7, dir8, dir10 := addDir(t, m1, 7), addDir(t, m1, 8), addDir(t, m1, 10) // 10: 工作空间已删, 只有目录
	notAWorkspace := filepath.Join(root, "workspaces", "not-a-workspace")
	if err := os.MkdirAll(notAWorkspace, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []int64{7, 12} { // 12: 工作空间已删, 只有团队
		if _, err := runstore.New(m1.Store).EnsureTeam(context.Background(), runstore.EnsureTeamParams{WorkspaceID: p, Name: "Flow", AutomatorID: "x:flow"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := m1.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	exists := func(_ context.Context, id int64) (bool, error) { return id == 7, nil }
	m2 := newModule(t, db, root, exists)
	defer m2.Close(context.Background())
	waitUntil(t, "工作空间已不存在的会话与目录清掉了", func() bool {
		return sessionsOf(m2, 8) == 0 && sessionsOf(m2, 9) == 0 && gone(dir8) && gone(dir10)
	})
	for _, id := range []string{"8", "10"} {
		if found, _ := filepath.Glob(filepath.Join(root, "trash", "*", "workspaces", id, "note.txt")); len(found) != 1 {
			t.Fatalf("工作空间 %s 的目录应挪进回收站: %v", id, found)
		}
	}
	waitUntil(t, "只有团队的工作空间也清掉了", func() bool {
		list, err := runstore.New(m2.Store).WorkspaceTeams(context.Background(), 12)
		return err == nil && len(list) == 0
	})
	if list, err := runstore.New(m2.Store).WorkspaceTeams(context.Background(), 7); err != nil || len(list) != 1 {
		t.Fatalf("还在的工作空间的团队不动: %v %v", list, err)
	}
	if sessionsOf(m2, 7) != 1 || gone(dir7) {
		t.Fatalf("还在的工作空间不动: 会话 %d, 目录在 %v", sessionsOf(m2, 7), !gone(dir7))
	}
	if gone(notAWorkspace) {
		t.Fatal("名字不是工作空间 id 的目录不碰")
	}
}

// 查询工作空间是否存在出错: 跳过, 绝不当成不存在而清理.
func TestStartupDoesNotCleanUpAWorkspaceWhoseLookupFails(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	m1 := newModule(t, db, root, nil)
	addSession(t, m1, 6) // 工作空间还在
	addSession(t, m1, 7)
	addSession(t, m1, 8)
	dir7, dir8 := addDir(t, m1, 7), addDir(t, m1, 8)
	if err := m1.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	asked := map[int64]bool{}
	exists := func(_ context.Context, id int64) (bool, error) {
		mu.Lock()
		asked[id] = true
		mu.Unlock()
		if id == 7 {
			return false, errors.New("内核暂时不可用")
		}
		return id == 6, nil
	}
	m2 := newModule(t, db, root, exists)
	defer m2.Close(context.Background())
	waitUntil(t, "工作空间 8 (确定不存在) 清掉了", func() bool { return sessionsOf(m2, 8) == 0 && gone(dir8) })
	mu.Lock()
	defer mu.Unlock()
	if !asked[7] {
		t.Fatal("工作空间 7 也该被查过")
	}
	if sessionsOf(m2, 7) != 1 || gone(dir7) {
		t.Fatalf("查询出错的工作空间不清理: 会话 %d, 目录在 %v", sessionsOf(m2, 7), !gone(dir7))
	}
}

// 有顶层会话删不掉: 清理直接返回错误, 不碰 Workspace 的目录.
func TestCleanupDoesNotTouchTheWorkspaceWhileASessionCannotBeDeleted(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	ctx := context.Background()
	addSession(t, m, 7)
	dir := addDir(t, m, 7)
	if err := m.Close(ctx); err != nil { // Harness 关了, 删会话失败
		t.Fatal(err)
	}

	if err := m.cleanupWorkspace(ctx, 7, os.RemoveAll); err == nil {
		t.Fatal("会话删不掉应返回错误")
	}
	if sessionsOf(m, 7) != 1 {
		t.Fatalf("会话还在: %d", sessionsOf(m, 7))
	}
	if gone(filepath.Join(dir, "note.txt")) {
		t.Fatal("工作空间目录不能删")
	}
}

// 查到的工作空间一个都不存在 (新库, 换了库, 库与运行时目录对不上): 整段跳过, 会话与目录都不动, 也不建回收站.
func TestStartupLeavesEverythingWhenNoWorkspaceExists(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	m1 := newModule(t, db, root, nil)
	addSession(t, m1, 8)
	dir8, dir10 := addDir(t, m1, 8), addDir(t, m1, 10)
	if err := m1.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	logs := captureLog(t)
	m2 := newModule(t, db, root, func(context.Context, int64) (bool, error) { return false, nil })
	defer m2.Close(context.Background())
	waitUntil(t, "日志记下这次不清理", func() bool { return strings.Contains(logs.String(), "no referenced workspace exists") })
	if sessionsOf(m2, 8) != 1 || gone(dir8) || gone(dir10) || !gone(filepath.Join(root, "trash")) {
		t.Fatalf("什么都不该动: 会话 %d, 目录 8 在 %v, 目录 10 在 %v", sessionsOf(m2, 8), !gone(dir8), !gone(dir10))
	}
}

// 换了库 (新库已经建过自己的工作空间): 这个库没发过的 id 的目录属于另一个库, 不清理; 这个库删掉了的照常清理.
func TestStartupLeavesTheWorkspacesOfAnotherDatabase(t *testing.T) {
	db := openTestDB(t)
	root := t.TempDir()
	m1 := newModule(t, db, root, nil)
	addSession(t, m1, 1) // 这个库的, 还在
	dir1, dir2, dir343 := addDir(t, m1, 1), addDir(t, m1, 2), addDir(t, m1, 343)
	if err := m1.Close(context.Background()); err != nil {
		t.Fatal(err)
	}

	logs := captureLog(t)
	m2 := newModuleLooking(t, db, root, func(_ context.Context, id int64) (WorkspaceInfo, error) {
		// 1 在, 2 是这个库删掉了的, 343 这个库从没建过
		return WorkspaceInfo{Exists: id == 1, Foreign: id > 2}, nil
	})
	defer m2.Close(context.Background())
	waitUntil(t, "这个库删掉了的工作空间清掉了", func() bool { return gone(dir2) })
	waitUntil(t, "日志记下另一个库的工作空间", func() bool { return strings.Contains(logs.String(), "never created these workspaces") })
	if gone(dir1) || gone(filepath.Join(dir343, "note.txt")) {
		t.Fatalf("还在的与另一个库的工作空间不动: 目录 1 在 %v, 目录 343 在 %v", !gone(dir1), !gone(dir343))
	}
}

// lockedBuffer 收下后台协程写的日志.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// captureLog 让标准日志写进一个缓冲, 测试结束改回标准错误.
func captureLog(t *testing.T) *lockedBuffer {
	buf := &lockedBuffer{}
	log.SetOutput(buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return buf
}
