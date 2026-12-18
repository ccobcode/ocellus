package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// 会话的删除 (移进回收站), 恢复, 彻底删除与列表 (经 HTTP 接口), 回收站的到期清理, 工作空间删除时的清理.

// trashedView 是会话接口回答里这些测试看的字段.
type trashedView struct {
	ID              int64      `json:"id"`
	ParentSessionID *int64     `json:"parent_session_id"`
	ArchivedAt      *time.Time `json:"archived_at"`
	DeletedAt       *time.Time `json:"deleted_at"`
	ExpiresAt       *time.Time `json:"expires_at"`
	AutomatorID     *string    `json:"automator_id"`
}

// trashClient 发请求, 返回状态码, 信封里的 data 与 message; list 列会话, 给出 id (按接口的顺序).
type trashClient struct {
	t *testing.T
	h http.Handler
}

func (c trashClient) call(method, target string, body any) (int, json.RawMessage, string) {
	c.t.Helper()
	var rd *strings.Reader
	if body == nil {
		rd = strings.NewReader("")
	} else {
		raw, _ := json.Marshal(body)
		rd = strings.NewReader(string(raw))
	}
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, httptest.NewRequest(method, target, rd))
	var env struct {
		Data    json.RawMessage `json:"data"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		c.t.Fatalf("%s %s: 响应不是信封: %s", method, target, w.Body.String())
	}
	return w.Code, env.Data, env.Message
}

func (c trashClient) view(method, target string, body any) trashedView {
	c.t.Helper()
	code, data, msg := c.call(method, target, body)
	var v trashedView
	if err := json.Unmarshal(data, &v); code != http.StatusOK || err != nil {
		c.t.Fatalf("%s %s: %d %s %s", method, target, code, msg, data)
	}
	return v
}

func (c trashClient) list(query string) []int64 {
	c.t.Helper()
	code, data, msg := c.call("GET", "/sessions?"+query, nil)
	var page struct {
		Items []trashedView `json:"items"`
		Total int           `json:"total"`
	}
	if err := json.Unmarshal(data, &page); code != http.StatusOK || err != nil || page.Total != len(page.Items) {
		c.t.Fatalf("列会话 %s: %d %s %s", query, code, msg, data)
	}
	out := []int64{}
	for _, s := range page.Items {
		out = append(out, s.ID)
	}
	return out
}

// addChild 在顶层会话下面放一个子会话 (直接写库, 不经模型).
func addChild(t *testing.T, m *Module, parent int64) int64 {
	t.Helper()
	s := &session.Session{WorkspaceID: 7, ParentSessionID: &parent, Depth: 1, Role: "agent", Status: session.Stopped}
	if err := m.Store.CreateSession(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	return s.ID
}

func sorted(ids ...int64) []int64 {
	slices.Sort(ids)
	return ids
}

// 删除会话 (DELETE /sessions/{id}) 是移进回收站: 回答带 deleted_at 与 expires_at (7 天后). 回收站里的会话连同子会话不出现在各个列表里
// (工作空间的会话栏, 跨工作空间的列表, 树), deleted=true 跨工作空间列得出 (新删的在前, 子会话随顶层会话); 按 id 照常可读, 不接收输入 (409),
// 数据都在. 恢复 (POST /sessions/{id}/restore) 回到原来的列表; 彻底删除 (purge=true) 删掉数据, 在不在回收站里都一样. 子会话不能单独删除或恢复.
func TestDeletingASessionMovesItToTheTrash(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	c := trashClient{t, m.Handler()}
	root, other, kept := addSession(t, m, 7), addSession(t, m, 8), addSession(t, m, 7)
	child := addChild(t, m, root)
	if _, err := db.Exec(`INSERT INTO agent_messages (session_id, seq, role, kind, parts) VALUES ($1, 0, 'user', 'input', '[{"type":"text","text":"核对"}]')`, root); err != nil {
		t.Fatal(err)
	}

	v := c.view("DELETE", fmt.Sprintf("/sessions/%d", root), nil)
	if v.DeletedAt == nil || v.ExpiresAt == nil || !v.ExpiresAt.Equal(v.DeletedAt.Add(7*24*time.Hour)) {
		t.Fatalf("删除的回答带删除时间与到期时间 (7 天后): %+v", v)
	}
	if got := c.list("workspace_id=7&top_level=true"); !slices.Equal(got, []int64{kept}) {
		t.Fatalf("工作空间的会话栏没有它: %v", got)
	}
	if got := sorted(c.list("")...); !slices.Equal(got, sorted(other, kept)) {
		t.Fatalf("跨工作空间的列表没有它和它的子会话: %v", got)
	}
	if got := c.list(fmt.Sprintf("root_session_id=%d", root)); len(got) != 0 {
		t.Fatalf("缺省也不列它的树: %v", got)
	}
	if got := c.list("deleted=true&top_level=true"); !slices.Equal(got, []int64{root}) {
		t.Fatalf("回收站里列得出: %v", got)
	}
	if got := sorted(c.list(fmt.Sprintf("deleted=true&root_session_id=%d", root))...); !slices.Equal(got, sorted(root, child)) {
		t.Fatalf("子会话随顶层会话在回收站里: %v", got)
	}
	c.view("DELETE", fmt.Sprintf("/sessions/%d", other), nil)
	if got := c.list("deleted=true&top_level=true"); !slices.Equal(got, []int64{other, root}) {
		t.Fatalf("回收站跨工作空间, 新删的在前: %v", got)
	}
	for _, id := range []int64{root, child} {
		if v := c.view("GET", fmt.Sprintf("/sessions/%d", id), nil); v.DeletedAt == nil || v.ExpiresAt == nil {
			t.Fatalf("按 id 照常可读, 带删除时间: %+v", v)
		}
	}
	if code, _, msg := c.call("POST", fmt.Sprintf("/sessions/%d/input", root), map[string]any{"text": "还在吗"}); code != http.StatusConflict || !strings.Contains(msg, store.ReadOnlyTrashed) {
		t.Fatalf("回收站里的会话不接收输入: %d %s", code, msg)
	}
	if code, data, _ := c.call("GET", fmt.Sprintf("/sessions/%d/messages?after=-1", root), nil); code != http.StatusOK || !strings.Contains(string(data), "核对") {
		t.Fatalf("历史都在: %d %s", code, data)
	}
	for _, r := range [][2]string{{"DELETE", fmt.Sprintf("/sessions/%d", child)}, {"POST", fmt.Sprintf("/sessions/%d/restore", child)}} {
		if code, _, msg := c.call(r[0], r[1], nil); code != http.StatusBadRequest {
			t.Fatalf("子会话不能单独 %s: %d %s", r, code, msg)
		}
	}

	if v := c.view("POST", fmt.Sprintf("/sessions/%d/restore", root), nil); v.DeletedAt != nil || v.ExpiresAt != nil {
		t.Fatalf("恢复的回答不再带删除时间: %+v", v)
	}
	if got := sorted(c.list("workspace_id=7")...); !slices.Equal(got, sorted(root, child, kept)) {
		t.Fatalf("恢复之后整棵树回到原来的列表: %v", got)
	}
	if got := c.list("deleted=true&top_level=true"); !slices.Equal(got, []int64{other}) {
		t.Fatalf("恢复之后不在回收站里: %v", got)
	}
	if code, _, _ := c.call("POST", fmt.Sprintf("/sessions/%d/input", root), map[string]any{"text": "接着做"}); code != http.StatusAccepted {
		t.Fatalf("恢复之后照常接收输入: %d", code)
	}

	if code, _, _ := c.call("DELETE", fmt.Sprintf("/sessions/%d?purge=yes", other), nil); code != http.StatusBadRequest {
		t.Fatalf("purge 只认 true: %d", code)
	}
	for _, id := range []int64{root, other} { // root 不在回收站里, other 在
		if code, data, msg := c.call("DELETE", fmt.Sprintf("/sessions/%d?purge=true", id), nil); code != http.StatusOK || len(data) != 0 {
			t.Fatalf("彻底删除 %d: %d %s %s", id, code, msg, data)
		}
	}
	for _, id := range []int64{root, child, other} {
		if code, _, _ := c.call("GET", fmt.Sprintf("/sessions/%d", id), nil); code != http.StatusNotFound {
			t.Fatalf("会话 %d 已彻底删除: %d", id, code)
		}
	}
	if got := c.list("deleted=true"); len(got) != 0 {
		t.Fatalf("回收站空了: %v", got)
	}
	if code, _, _ := c.call("DELETE", "/sessions/999999", nil); code != http.StatusNotFound {
		t.Fatalf("没有的会话: %d", code)
	}
}

// 归档了的会话跨工作空间列得出 (archived=true, 新归档的在前), 回收站里的不列; 取消归档 (PATCH archived=false) 之后不再列.
func TestArchivedSessionsAreListedAcrossWorkspaces(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	c := trashClient{t, m.Handler()}
	a7, a8, plain := addSession(t, m, 7), addSession(t, m, 8), addSession(t, m, 7)
	for _, id := range []int64{a7, a8} {
		if v := c.view("PATCH", fmt.Sprintf("/sessions/%d", id), map[string]any{"archived": true}); v.ArchivedAt == nil {
			t.Fatalf("归档: %+v", v)
		}
	}
	if got := c.list("archived=true"); !slices.Equal(got, []int64{a8, a7}) {
		t.Fatalf("归档了的跨工作空间列, 新归档的在前: %v", got)
	}
	if got := c.list("archived=true&workspace_id=7"); !slices.Equal(got, []int64{a7}) {
		t.Fatalf("一个工作空间里归档了的: %v", got)
	}
	if got := sorted(c.list("")...); !slices.Equal(got, sorted(a7, a8, plain)) {
		t.Fatalf("缺省的列表照旧连同归档了的一起列: %v", got)
	}
	c.view("DELETE", fmt.Sprintf("/sessions/%d", a7), nil)
	if got := c.list("archived=true"); !slices.Equal(got, []int64{a8}) {
		t.Fatalf("回收站里的不列: %v", got)
	}
	if got := c.list("archived=true&deleted=true"); !slices.Equal(got, []int64{a7}) {
		t.Fatalf("回收站里归档了的: %v", got)
	}
	c.view("PATCH", fmt.Sprintf("/sessions/%d", a8), map[string]any{"archived": false})
	if got := c.list("archived=true"); len(got) != 0 {
		t.Fatalf("取消归档之后不再列: %v", got)
	}
}

// 团队名下的会话 (连同子会话) 不能人工归档, 删除或改写重发 (均回 409 并什么也不改); 停止, 取消归档与恢复照常,
// 并且 GET /sessions?origin=user 只列用户会话, origin=team 只列团队会话. 工作空间删除时的清理经 Harness.Delete 照常彻底删除.
func TestTeamSessionsCannotBeArchivedTrashedOrRewritten(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	c := trashClient{t, m.Handler()}
	userSid := addSession(t, m, 7)
	sid := addSession(t, m, 7)
	kid := addChild(t, m, sid)
	for _, q := range []string{
		`INSERT INTO agent_teams (id, workspace_id, name, automator_id) VALUES (900, 7, 'Watch', 'wp:watch')`,
		fmt.Sprintf(`INSERT INTO agent_team_sessions (team_id, session_id, label) VALUES (900, %d, 'helper')`, sid),
	} {
		if _, err := db.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	// origin=user / origin=team filtering
	if got := c.list("workspace_id=7&top_level=true&origin=user"); !slices.Equal(got, []int64{userSid}) {
		t.Fatalf("origin=user should return only user sessions, got %v", got)
	}
	if got := c.list("workspace_id=7&top_level=true&origin=team"); !slices.Equal(got, []int64{sid}) {
		t.Fatalf("origin=team should return only team sessions, got %v", got)
	}

	// Archive, trash, child trash, and rewrite are refused with 409 and mutate nothing.
	for _, r := range []struct {
		method, target string
		body           any
	}{
		{"DELETE", fmt.Sprintf("/sessions/%d", sid), nil},
		{"DELETE", fmt.Sprintf("/sessions/%d", kid), nil},
		{"PATCH", fmt.Sprintf("/sessions/%d", sid), map[string]any{"archived": true, "title": "changed"}},
		{"POST", fmt.Sprintf("/sessions/%d/rewrite", sid), map[string]any{"seq": 0, "text": "changed"}},
	} {
		code, _, msg := c.call(r.method, r.target, r.body)
		if code != http.StatusConflict || !strings.Contains(msg, "team Watch") {
			t.Fatalf("%s %s: %d %s", r.method, r.target, code, msg)
		}
	}
	v := c.view("GET", fmt.Sprintf("/sessions/%d", sid), nil)
	if v.DeletedAt != nil || v.ArchivedAt != nil || v.AutomatorID == nil || *v.AutomatorID != "wp:watch" {
		t.Fatalf("refused mutations must leave team session untouched: %+v", v)
	}
	if s, err := m.Store.Session(ctx, sid); err != nil || s.Title == "changed" {
		t.Fatalf("refused archive patch must not modify title: %+v %v", s, err)
	}

	// Stopping, unarchiving, and restoring (for archived/trashed team sessions) are allowed.
	if code, _, msg := c.call("POST", fmt.Sprintf("/sessions/%d/interrupt", sid), nil); code != http.StatusOK {
		t.Fatalf("interrupt team session: %d %s", code, msg)
	}
	if v := c.view("PATCH", fmt.Sprintf("/sessions/%d", sid), map[string]any{"archived": false}); v.ArchivedAt != nil {
		t.Fatalf("unarchive team session: %+v", v)
	}
	if err := m.Harness.Trash(ctx, sid); err != nil {
		t.Fatalf("seed trashed team session: %v", err)
	}
	if v := c.view("POST", fmt.Sprintf("/sessions/%d/restore", sid), nil); v.DeletedAt != nil {
		t.Fatalf("restore legacy trashed team session: %+v", v)
	}

	// Deleting a team session for good goes through: the session is gone, its label stays so the Automator sees it deleted and replaces it.
	gone := addSession(t, m, 7)
	if _, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO agent_team_sessions (team_id, session_id, label) VALUES (900, %d, 'helper:2')`, gone)); err != nil {
		t.Fatal(err)
	}
	if code, _, msg := c.call("DELETE", fmt.Sprintf("/sessions/%d?purge=true", gone), nil); code != http.StatusOK {
		t.Fatalf("purge team session: %d %s", code, msg)
	}
	var labels int
	if _, err := m.Store.Session(ctx, gone); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("a purged team session must be gone: %v", err)
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_team_sessions WHERE session_id = $1`, gone).Scan(&labels); err != nil || labels != 1 {
		t.Fatalf("a purged team session keeps its label: %d %v", labels, err)
	}

	m.WorkspaceDeleted(7)
	waitUntil(t, "workspace deletion purges team sessions and their children", func() bool {
		_, err1 := m.Store.Session(ctx, sid)
		_, err2 := m.Store.Session(ctx, kid)
		return errors.Is(err1, store.ErrNotFound) && errors.Is(err2, store.ErrNotFound)
	})
}

// 回收站的到期清理 (时钟由调用方给): 删除满 7 天的顶层会话连同子树彻底删除; 不满的留在回收站里, 不在回收站里的不动.
func TestTheTrashIsPurgedAfterSevenDays(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	old, fresh, live := addSession(t, m, 7), addSession(t, m, 8), addSession(t, m, 7)
	oldKid := addChild(t, m, old)
	t0 := time.Now().Truncate(time.Second) // 后台按真实时间清的那一次 (启动时) 碰不到它们
	for id, at := range map[int64]time.Time{old: t0, fresh: t0.Add(time.Hour)} {
		if err := m.Harness.Trash(ctx, id); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET deleted_at=$2 WHERE root_session_id=$1`, id, at); err != nil {
			t.Fatal(err)
		}
	}
	exists := func(id int64) bool {
		t.Helper()
		_, err := m.Store.Session(ctx, id)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			t.Fatal(err)
		}
		return err == nil
	}

	m.purgeExpiredTrash(ctx, t0.Add(7*24*time.Hour-time.Second))
	if !exists(old) || !exists(oldKid) || !exists(fresh) {
		t.Fatal("还不满 7 天的都留着")
	}
	m.purgeExpiredTrash(ctx, t0.Add(7*24*time.Hour))
	if exists(old) || exists(oldKid) {
		t.Fatal("满 7 天的连同子会话彻底删除")
	}
	if s, err := m.Store.Session(ctx, fresh); err != nil || s.DeletedAt == nil || !exists(live) {
		t.Fatalf("不满 7 天的留在回收站里, 不在回收站里的不动: %+v %v", s, err)
	}
	m.purgeExpiredTrash(ctx, t0.Add(7*24*time.Hour+time.Hour))
	if exists(fresh) || !exists(live) {
		t.Fatal("到期了的照样清掉, 不在回收站里的不动")
	}
}

// purgeWatch 声明一个 Automator (pw:flow), 把投给它的 session.purged 交给 got.
type purgeWatch struct{ got chan<- SessionPurged }

func (purgeWatch) ID() string { return "pw" }

func (p purgeWatch) Register(r *plugin.Registrar) error {
	r.AddAutomator(automator.Automator{ID: "flow", Rules: []automator.Rule{{Name: "purged", On: automator.OnDomain(KindSessionPurged),
		Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var in SessionPurged
			if err := ev.Decode(&in); err != nil {
				return nil, err
			}
			p.got <- in
			return nil, nil
		}}}})
	return nil
}

// 彻底删除会话 (控制台的 purge=true, 回收站的到期清理) 之后, 顶层会话与它子树里的会话各发一条 session.purged {workspace_id, session_id},
// 投给工作空间里订阅它的开关; 移进回收站不发.
func TestPurgingASessionPublishesSessionPurged(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	got := make(chan SessionPurged, 16)
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(ctx, Deps{DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{purgeWatch{got}}, nil),
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) { return WorkspaceInfo{Exists: id == 7}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	c := trashClient{t, m.Handler()}
	teamOf(t, m, 7, "pw:flow", "")
	root, expired := addSession(t, m, 7), addSession(t, m, 7)
	child := addChild(t, m, root)

	c.view("DELETE", fmt.Sprintf("/sessions/%d", root), nil)
	if code, _, msg := c.call("DELETE", fmt.Sprintf("/sessions/%d?purge=true", root), nil); code != http.StatusOK {
		t.Fatalf("彻底删除: %d %s", code, msg)
	}
	if err := m.Harness.Trash(ctx, expired); err != nil {
		t.Fatal(err)
	}
	m.purgeExpiredTrash(ctx, time.Now().Add(store.TrashRetention+time.Minute))

	waitUntil(t, "三个会话各投了一条", func() bool { return len(got) >= 3 })
	waitUntil(t, "事件表清空", func() bool {
		var n int
		_ = db.QueryRowContext(ctx, `SELECT count(*) FROM agent_events`).Scan(&n)
		return n == 0
	})
	var ids []int64
	for len(got) > 0 {
		ev := <-got
		if ev.WorkspaceID != 7 {
			t.Fatalf("payload 带会话的工作空间: %+v", ev)
		}
		ids = append(ids, ev.SessionID)
	}
	if want := sorted(root, child, expired); !slices.Equal(sorted(ids...), want) {
		t.Fatalf("彻底删除的会话 (连同子会话) 各一条, 移进回收站不发: %v, 想要 %v", ids, want)
	}
}

// 启动时清一次回收站: 上次运行时删除, 到启动时已经满 7 天的会话彻底删除, 不满的留着.
func TestStartupPurgesTheExpiredTrash(t *testing.T) {
	db := openTestDB(t)
	home := t.TempDir()
	ctx := context.Background()
	m1 := newModule(t, db, home, nil)
	expired, fresh := addSession(t, m1, 7), addSession(t, m1, 7)
	for _, id := range []int64{expired, fresh} {
		if err := m1.Harness.Trash(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := m1.Close(ctx); err != nil {
		t.Fatal(err)
	}
	// 关掉之后再拨删除时间: 只有下一次启动的那一次清理看得到它到期了.
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET deleted_at = now() - $2 * interval '1 microsecond' WHERE id=$1`, expired, (8 * 24 * time.Hour).Microseconds()); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, home, nil)
	defer m2.Close(ctx)
	waitUntil(t, "启动时清掉到期的", func() bool {
		_, err := m2.Store.Session(ctx, expired)
		return errors.Is(err, store.ErrNotFound)
	})
	if s, err := m2.Store.Session(ctx, fresh); err != nil || s.DeletedAt == nil {
		t.Fatalf("不满 7 天的留在回收站里: %+v %v", s, err)
	}
}

// 工作空间删除时照常彻底删除它的会话: 回收站里的 (连同子会话) 也一起删掉, 不留在回收站里; 别的工作空间的不动.
func TestAWorkspaceDeletedPurgesItsTrashToo(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	trashed, live, elsewhere := addSession(t, m, 7), addSession(t, m, 7), addSession(t, m, 8)
	addChild(t, m, trashed)
	for _, id := range []int64{trashed, elsewhere} {
		if err := m.Harness.Trash(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	m.WorkspaceDeleted(7)
	left := func(ws int64) int {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM agent_sessions WHERE workspace_id=$1`, ws).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	waitUntil(t, "工作空间 7 的会话连同回收站里的都彻底删除", func() bool { return left(7) == 0 })
	if _, err := m.Store.Session(ctx, live); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("不在回收站里的也删了: %v", err)
	}
	if s, err := m.Store.Session(ctx, elsewhere); err != nil || s.DeletedAt == nil {
		t.Fatalf("别的工作空间回收站里的不动: %+v %v", s, err)
	}
}
