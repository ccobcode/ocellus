package agent

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// formsPlugin 声明一个表单 Role forms:recon: 一项是一个主机, target 标识它.
type formsPlugin struct{}

func (formsPlugin) ID() string { return "forms" }

var reconItem = json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"},"remark":{"type":"string"}},"required":["target"]}`)

func (formsPlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "recon", Description: "collects hosts", Prompt: "collect", Tools: []string{"Read"},
		Form: &role.Form{Item: reconItem, Key: "target", Alone: true}})
	r.AddRole(role.Role{Name: "parallel", Description: "allows concurrent forms", Prompt: "collect", Tools: []string{"Read"},
		Form: &role.Form{Item: reconItem, Key: "target", Alone: false}})
	return nil
}

// formsModule 是带 forms 插件的模块, 工作空间 7 与 8 都在.
func formsModule(t *testing.T, db *sql.DB, developer bool) *Module {
	t.Helper()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(context.Background(), Deps{DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{formsPlugin{}}, nil), Developer: developer,
		WorkspaceIDs: func(context.Context) ([]int64, error) { return []int64{7, 8}, nil },
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) {
			return WorkspaceInfo{Exists: id == 7 || id == 8}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// 表单会话不出现在给用户看的任何列表里: 会话列表的各种筛选与搜索, 工作空间流 (左栏), 工作空间动态, 首页概况与团队; 开发者模式下列出来.
func TestFormSessionsStayOutOfEveryUserFacingList(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := formsModule(t, db, false)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mk := func(r, title string, status session.Status) int64 {
		t.Helper()
		s := &session.Session{WorkspaceID: 7, Role: r, Title: title, Status: status}
		if err := m.Store.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		exec(`UPDATE agent_sessions SET user_input_at=now() WHERE id=$1`, s.ID)
		exec(`INSERT INTO agent_messages (session_id, seq, role, parts) VALUES ($1, 0, 'user', '[{"type":"text","text":"needle"}]')`, s.ID)
		return s.ID
	}
	plain := mk("agent", "needle plain", session.Stopped)
	running := mk("forms:recon", "needle form", session.Running)
	failed := mk("forms:recon", "needle form", session.Stopped)
	exec(`INSERT INTO agent_rounds (session_id, round, kind, started_at, ended_at, end_reason) VALUES ($1, 1, 'run', now(), now(), 'api_error')`, failed)
	exec(`UPDATE agent_sessions SET round=1 WHERE id=$1`, failed)
	archived := mk("forms:recon", "needle form", session.Stopped)
	exec(`UPDATE agent_sessions SET archived_at=now() WHERE id=$1`, archived)
	trashed := mk("forms:recon", "needle form", session.Stopped)
	exec(`UPDATE agent_sessions SET deleted_at=now() WHERE id=$1`, trashed)
	exec(`INSERT INTO agent_rounds (session_id, round, kind, started_at, ended_at, end_reason) VALUES ($1, 1, 'run', now(), now(), 'natural')`, running)
	exec(`UPDATE agent_sessions SET round=1 WHERE id=$1`, running)

	req := moduleRequester(t, m)
	for _, path := range []string{
		"/sessions", "/sessions?workspace_id=7", "/sessions?workspace_id=7&origin=user", "/sessions?workspace_id=7&top_level=true&order=user_input",
		"/sessions?q=needle", "/sessions?workspace_id=7&q=needle", "/sessions?workspace_id=7&failed=true", "/sessions?workspace_id=7&archived=true",
		"/sessions?deleted=true", "/sessions?workspace_id=7&status=running,idle", "/sessions?root_session_id=" + itoa(running),
		"/activity", "/workspaces/7/teams",
	} {
		code, data := req("GET", path, nil)
		if code != http.StatusOK || strings.Contains(string(data), "forms:recon") {
			t.Errorf("%s 列出了表单会话: %d %s", path, code, data)
		}
	}
	if _, data := req("GET", "/sessions?workspace_id=7", nil); !strings.Contains(string(data), "needle plain") {
		t.Fatalf("普通会话照常列出: %s", data)
	}
	if code, data := req("GET", "/overview", nil); code != http.StatusOK ||
		!strings.Contains(string(data), `"running_ids":[]`) || !strings.Contains(string(data), `"session":{"failed":0}`) {
		t.Errorf("首页概况不数表单会话: %d %s", code, data)
	}

	// 工作空间流 (左栏): 表单会话的会话行变了不推, 普通会话照推.
	srv := httptest.NewServer(m.Handler())
	defer srv.Close()
	sctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	sreq, _ := http.NewRequestWithContext(sctx, "GET", srv.URL+"/workspaces/7/stream", nil)
	resp, err := http.DefaultClient.Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	for _, id := range []int64{running, failed, plain} {
		if err := m.Harness.Rename(ctx, id, "renamed"); err != nil {
			t.Fatal(err)
		}
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if strings.Contains(line, "forms:recon") {
			t.Fatalf("工作空间流推了表单会话: %s", line)
		}
		if strings.Contains(line, `"session_id":`+itoa(plain)) {
			break
		}
	}
	if sc.Err() != nil {
		t.Fatalf("没等到普通会话的帧: %v", sc.Err())
	}
	cancel()
	resp.Body.Close()
	m.Close(ctx)

	dev := formsModule(t, db, true)
	defer dev.Close(ctx)
	if _, data := moduleRequester(t, dev)("GET", "/sessions?workspace_id=7", nil); !strings.Contains(string(data), "forms:recon") {
		t.Fatalf("开发者模式下列出表单会话: %s", data)
	}
}

// 表单会话的接口: 开始 (不是表单 Role 400, 同工作空间同 Role 有运行中的 409), 按工作空间与 Role 取最近一个没归档的 (没有时 null),
// 按会话 id 取; 归档 (会话接口) 之后就取不到了.
func TestTheFormsAPI(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := formsModule(t, db, false)
	defer m.Close(ctx)
	req := moduleRequester(t, m)

	for _, r := range []string{"agent", "nope", ""} {
		if code, _ := req("POST", "/forms", map[string]any{"workspace_id": 7, "role": r}); code != http.StatusBadRequest {
			t.Fatalf("%q 不是表单 Role: %d", r, code)
		}
	}
	if code, _ := req("GET", "/forms?workspace_id=7&role=agent", nil); code != http.StatusBadRequest {
		t.Fatalf("按不是表单 Role 取: %d", code)
	}
	// data 为 null (moduleRequester 把它读成空的 RawMessage)
	null := func(data json.RawMessage) bool { return len(data) == 0 || string(data) == "null" }
	if code, data := req("GET", "/forms?workspace_id=7&role=forms:recon", nil); code != http.StatusOK || !null(data) {
		t.Fatalf("还没有表单会话: %d %s", code, data)
	}
	busy := &session.Session{WorkspaceID: 7, Role: "forms:recon", Status: session.Running}
	if err := m.Store.CreateSession(ctx, busy); err != nil {
		t.Fatal(err)
	}
	if code, _ := req("POST", "/forms", map[string]any{"workspace_id": 7, "role": "forms:recon"}); code != http.StatusConflict {
		t.Fatalf("同工作空间同 Role 已有运行中的: %d", code)
	}

	// 先前一次已经结束, 没用掉的尝试: 之后开始的那次才是这个 Role 的表单.
	earlier := &session.Session{WorkspaceID: 8, Role: "forms:recon", Status: session.Stopped}
	if err := m.Store.CreateSession(ctx, earlier); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET user_input_at=now()-interval '1 hour' WHERE id=$1`, earlier.ID); err != nil {
		t.Fatal(err)
	}

	code, data := req("POST", "/forms", map[string]any{"workspace_id": 8, "role": "forms:recon", "input": "acme"})
	var form struct {
		SessionID   int64             `json:"session_id"`
		WorkspaceID int64             `json:"workspace_id"`
		Role        string            `json:"role"`
		Status      string            `json:"status"`
		CreatedAt   time.Time         `json:"created_at"`
		Key         string            `json:"key"`
		Schema      json.RawMessage   `json:"schema"`
		Items       []json.RawMessage `json:"items"`
		Seq         *int              `json:"seq"`
	}
	if err := json.Unmarshal(data, &form); err != nil || code != http.StatusCreated || form.SessionID == 0 || form.WorkspaceID != 8 ||
		form.Role != "forms:recon" || form.Status != "running" || form.CreatedAt.IsZero() || form.Key != "target" ||
		string(form.Schema) != string(reconItem) || form.Items == nil || len(form.Items) != 0 || form.Seq == nil {
		t.Fatalf("开始一个表单会话: %d %s (%v)", code, data, err)
	}
	id := itoa(form.SessionID)
	for _, path := range []string{"/forms?workspace_id=8&role=forms:recon", "/forms/" + id} {
		if code, data := req("GET", path, nil); code != http.StatusOK || !strings.Contains(string(data), `"session_id":`+id) {
			t.Fatalf("%s: %d %s", path, code, data)
		}
	}
	plain := addSession(t, m, 8)
	if code, _ := req("GET", "/forms/"+itoa(plain), nil); code != http.StatusNotFound {
		t.Fatalf("普通会话不是表单会话: %d", code)
	}
	if code, _ := req("PATCH", "/sessions/"+id, map[string]any{"archived": true}); code != http.StatusOK {
		t.Fatalf("归档: %d", code)
	}
	if code, data := req("GET", "/forms?workspace_id=8&role=forms:recon", nil); code != http.StatusOK || !null(data) {
		t.Fatalf("最近一次的表单会话归档了就是用掉了, 不退回更早的尝试: %d %s", code, data)
	}

	// Alone=false 的表单 Role 允许在同一工作空间内并发运行多个表单会话.
	busyParallel := &session.Session{WorkspaceID: 7, Role: "forms:parallel", Status: session.Running}
	if err := m.Store.CreateSession(ctx, busyParallel); err != nil {
		t.Fatal(err)
	}
	if code, data := req("POST", "/forms", map[string]any{"workspace_id": 7, "role": "forms:parallel", "input": "second"}); code != http.StatusCreated {
		t.Fatalf("Alone=false should allow concurrent form sessions: %d %s", code, data)
	}
}
