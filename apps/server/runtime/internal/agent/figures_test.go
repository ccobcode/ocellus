package agent

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// listedWorkspaces 是宿主的工作空间 7, 8, 9.
func listedWorkspaces(context.Context) ([]int64, error) { return []int64{7, 8, 9}, nil }

// 首页概况接在模块上: 工作空间数只数宿主列出的工作空间; 在跑只看会话 (有会话在跑, 或者空闲而子会话, 后台 shell 还在跑), 有团队
// 而没有会话在跑的不算; 失败的会话只数顶层会话.
func TestTheOverviewCountsWorkspacesAndFailedSessions(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	// 7, 8, 9 都在: 启动时对照工作空间的清理不会删掉它们的会话.
	lookup := func(_ context.Context, id int64) (WorkspaceInfo, error) {
		return WorkspaceInfo{Exists: id == 7 || id == 8 || id == 9}, nil
	}
	m, err := New(ctx, Deps{DB: db, Config: cfg, WorkspaceIDs: listedWorkspaces, Source: plugin.NewSource([]plugin.Plugin{acmePlugin{}}, nil), LookupWorkspace: lookup})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// 7 有团队但没有会话在跑: 不算在跑.
	exec(`INSERT INTO agent_teams (id, workspace_id, name, automator_id) VALUES (700, 7, 'Review', 'acme:review'), (800, 8, 'Review', 'acme:review'), (900, 9, 'Old', 'gone:old')`)
	mk := func(ws int64, parent *int64, status session.Status, endReason string) int64 {
		t.Helper()
		s := &session.Session{WorkspaceID: ws, ParentSessionID: parent, Role: "agent", Status: status}
		if err := m.Store.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		if endReason != "" {
			exec(`INSERT INTO agent_rounds (session_id, round, kind, ended_at, end_reason) VALUES ($1, 1, 'run', now(), $2)`, s.ID, endReason)
			exec(`UPDATE agent_sessions SET round=1 WHERE id=$1`, s.ID)
		}
		return s.ID
	}
	mk(8, nil, session.Running, "")                 // 8 有会话在跑
	mk(9, nil, session.Idle, "natural")             // 9 的会话空闲, 但子会话或后台 shell 还在跑
	top := mk(9, nil, session.Stopped, "api_error") // 9 的会话失败了
	mk(9, &top, session.Stopped, "api_error")       // 子会话不算
	mk(8, nil, session.Stopped, "api_error")        // 8 也有一个失败的

	req := moduleRequester(t, m)
	code, data := req("GET", "/overview", nil)
	want := `{"workspace":{"total":3,"running":2,"running_ids":[8,9],"experts":1},"session":{"failed":2}}`
	if code != http.StatusOK || string(data) != want {
		t.Fatalf("首页概况: %d\n%s\n想要\n%s", code, data, want)
	}
	if code, data := req("GET", "/sessions?failed=true&top_level=true", nil); code != http.StatusOK || !strings.Contains(string(data), `"total":2`) {
		t.Fatalf("失败的会话同会话列表的筛选: %d %s", code, data)
	}
}
