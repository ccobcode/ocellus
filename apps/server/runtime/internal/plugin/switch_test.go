package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

// 清单里 Automator 的订阅: hook / domain / every / wake / automator 写且只写一种; when 只用于 hook, 只认 role, 写了别的不悄悄放宽.
func TestManifestRulesAcceptTheFiveSubscriptionsAndOnlyARoleCondition(t *testing.T) {
	for name, tc := range map[string]struct {
		rule Rule
		ok   bool
	}{
		"hook":              {Rule{On: Trigger{Hook: "Stop"}}, true},
		"hook 带 role":       {Rule{On: Trigger{Hook: "Stop"}, When: json.RawMessage(`{"role":"sd:planner"}`)}, true},
		"domain":            {Rule{On: Trigger{Domain: "goal.created"}}, true},
		"every":             {Rule{On: Trigger{Every: 60}}, true},
		"wake":              {Rule{On: Trigger{Wake: true}}, true},
		"automator":         {Rule{On: Trigger{Automator: "action.failed"}}, true},
		"automator 不认识的种类":  {Rule{On: Trigger{Automator: "action.done"}}, false},
		"没有订阅":              {Rule{}, false},
		"两种订阅":              {Rule{On: Trigger{Hook: "Stop", Wake: true}}, false},
		"when 用在 hook 之外":   {Rule{On: Trigger{Wake: true}, When: json.RawMessage(`{"role":"sd:planner"}`)}, false},
		"when 写了 role 之外的键": {Rule{On: Trigger{Hook: "Stop"}, When: json.RawMessage(`{"reason":"natural"}`)}, false},
	} {
		_, err := triggerOf(tc.rule.On)
		if err == nil {
			_, err = whenOf(tc.rule)
		}
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	when, err := whenOf(Rule{On: Trigger{Hook: "Stop"}, When: json.RawMessage(`{"role":"sd:planner"}`)})
	if err != nil || !when(automator.Event{Payload: json.RawMessage(`{"agent_type":"sd:planner"}`)}) || when(automator.Event{Payload: json.RawMessage(`{"agent_type":"sd:worker"}`)}) {
		t.Fatalf("when.role 比的是事件所在会话的 Role: %v", err)
	}
}

// 用 testdata/switchdemo (按开关模型写的最小插件) 走一遍协议: 打开开关投递 switch 事件, 规则返回的 start_session 建出计划会话 (带着 pinned);
// 会话的工具调用 env 带 Automator, 开关与标签; 计划会话结束一轮投递 Stop (when.role), 请求带开关与会话快照, 调用期间只有只读的 session,
// 没有写会话的能力; 带 key 的 send 只发一次; 插件路由里 wake 排一个唤醒; workspace.deleted 的 payload.
func TestASwitchDrivesAPluginThroughTheProtocol(t *testing.T) {
	d := startDemo(t)
	st, db, h, eng := d.st, d.db, d.h, d.eng
	ctx := context.Background()
	serve := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d.mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	var entries []logEntry
	readLog := func() []logEntry {
		t.Helper()
		rec := serve("GET", "/plugins/sd/workspaces/7/log")
		var out []logEntry
		if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
			t.Fatalf("读插件的记录: %d %s", rec.Code, rec.Body.String())
		}
		return out
	}
	find := func(what string, match func(logEntry) bool) logEntry {
		t.Helper()
		var found logEntry
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			entries = readLog()
			for _, e := range entries {
				if match(e) {
					return e
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("等待超时: %s (记录: %+v)", what, entries)
		return found
	}

	list := eng.Automators()
	if len(list) != 1 || list[0].ID != "sd:auto" || list[0].Name != "开关演示" || list[0].Description != "打开后建一个计划会话" ||
		list[0].Plugin != "sd" || fmt.Sprint(list[0].Roles) != "[sd:planner sd:worker]" {
		t.Fatalf("清单里的 Automator: %+v", list)
	}
	teamID := demoTeam(t, eng).ID
	eng.OnDomainEvent(demoStartEvent{WorkspaceID: 7, TeamID: teamID})

	first := find("团队启动的调用", func(e logEntry) bool { return e.Rule == "on" })
	if first.Automator != "auto" || first.Event.Source != "domain" || first.Event.Kind != "demo.start" || first.Event.ID <= 0 ||
		first.Team.ID != teamID || first.Team.WorkspaceID != 7 || first.Sessions == nil || len(first.Sessions) != 0 {
		t.Fatalf("启动事件的调用: %+v", first)
	}
	var planner int64
	waitUntil(t, "计划会话跑完两轮 (第二轮的 next 带 key, 只发一次)", func() bool {
		if planner, _, _ = runstore.New(st).SessionOfLabel(ctx, teamID, "planner"); planner == 0 {
			return false
		}
		s, _ := h.Session(ctx, planner)
		return s.Round == 2 && s.Status == session.Stopped && countRows(t, db, `SELECT count(*) FROM agent_events`) == 0
	})
	if owner, err := eng.OwnerOf(ctx, planner); err != nil || owner == nil || !owner.Pinned || owner.Label != "planner" {
		t.Fatalf("start_session 带的 pinned 随归属记下: %+v %v", owner, err)
	}
	done := find("计划会话结束的调用", func(e logEntry) bool { return e.Rule == "planner-done" })
	if done.Event.Source != "harness" || done.Event.Kind != "Stop" || done.Event.SessionID != planner || done.Event.ID <= 0 || done.SessionRole != "sd:planner" {
		t.Fatalf("Stop 的调用: %+v", done)
	}
	if !strings.Contains(done.Refused, "unknown host capability") {
		t.Fatalf("调用期间没有写会话的能力 (createSession 是未知宿主能力): %q", done.Refused)
	}
	if len(done.Sessions) != 1 || done.Sessions[0] != (automator.SessionInfo{Label: "planner", SessionID: planner, Role: "sd:planner", Status: "stopped", Phase: session.PhaseNone, Round: 1, EndReason: "natural", Pinned: true}) {
		t.Fatalf("会话快照: %+v", done.Sessions)
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND kind='external' AND text='next'`, planner); n != 1 {
		t.Fatalf("带 key 的 send 只发一次: %d", n)
	}
	var kind, source string
	if err := db.QueryRow(`SELECT kind, sender FROM agent_inputs WHERE session_id=$1 ORDER BY id LIMIT 1`, planner).Scan(&kind, &source); err != nil || kind != "external" || source != "automator" {
		t.Fatalf("会话的第一条输入: %q %q %v", kind, source, err)
	}
	tool := find("计划会话的工具调用", func(e logEntry) bool { return e.Tool == "whoami" && e.Env.SessionID == planner })
	if tool.Env.WorkspaceID != 7 || tool.Env.Automator == nil || *tool.Env.Automator != "sd:auto" || tool.Env.TeamID == nil || *tool.Env.TeamID != teamID ||
		tool.Env.Label == nil || *tool.Env.Label != "planner" || !tool.Env.hasOwnerKeys {
		t.Fatalf("团队名下的会话的工具调用 env: %+v", tool.Env)
	}

	free, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "sd:worker", Input: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	freeTool := find("自由会话的工具调用", func(e logEntry) bool { return e.Tool == "whoami" && e.Env.SessionID == free.ID })
	if freeTool.Env.Automator != nil || freeTool.Env.TeamID != nil || freeTool.Env.TeamTemplate != nil || freeTool.Env.Label != nil || !freeTool.Env.hasOwnerKeys {
		t.Fatalf("不属于团队的会话, 归属字段为 null: %+v", freeTool.Env)
	}

	if rec := serve("POST", "/plugins/sd/workspaces/7/poke"); rec.Code != 200 {
		t.Fatalf("插件路由请求唤醒: %d %s", rec.Code, rec.Body.String())
	}
	woke := find("唤醒的调用", func(e logEntry) bool { return e.Rule == "wake" })
	if woke.Event.Source != "wake" || woke.Event.ID <= 0 || woke.Team.WorkspaceID != 7 {
		t.Fatalf("wake 的调用: %+v", woke)
	}

	eng.OnDomainEvent(event.WorkspaceDeleted{WorkspaceID: 7})
	drop := find("workspace.deleted 的调用", func(e logEntry) bool { return e.Rule == "drop" })
	var wp map[string]any
	if err := json.Unmarshal(drop.Event.Payload, &wp); err != nil || len(wp) != 1 || wp["workspace_id"] != float64(7) || len(drop.Sessions) != 1 {
		t.Fatalf("workspace.deleted: %+v %s", drop, drop.Event.Payload)
	}
	waitUntil(t, "投递之后删掉团队", func() bool {
		return countRows(t, db, `SELECT count(*) FROM agent_teams WHERE workspace_id=7`) == 0
	})
}

// automator.invoke carries sessions (with pinned, attention, retry_plan) and never goals/tasks/requirements/task_decisions.
// session.interrupted triggers set_session to mark attention = "paused", reflected in subsequent invoke snapshots.
func TestTheInvokeSnapshotCarriesSessionsOnly(t *testing.T) {
	d := startDemo(t)
	ctx := context.Background()
	serve := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		d.mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	_, planner := d.turnOn(t)
	if err := d.eng.OnSessionInterrupted(planner)(ctx, nil); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, "interrupted sets planner attention to paused", func() bool {
		o, _ := d.eng.OwnerOf(ctx, planner)
		return o != nil && o.Attention == runstore.AttentionPaused
	})
	if rec := serve("POST", "/plugins/sd/workspaces/7/poke"); rec.Code != 200 {
		t.Fatalf("请求唤醒: %d", rec.Code)
	}
	var woke map[string]json.RawMessage
	waitUntil(t, "wake receives snapshot with paused attention", func() bool {
		rec := serve("GET", "/plugins/sd/workspaces/7/log")
		var entries []map[string]json.RawMessage
		_ = json.Unmarshal(rec.Body.Bytes(), &entries)
		for _, e := range entries {
			if string(e["rule"]) == `"wake"` {
				woke = e
			}
		}
		return woke != nil
	})
	if !strings.Contains(string(woke["sessions"]), `"retry_plan":null`) ||
		!strings.Contains(string(woke["sessions"]), `"pinned":true`) ||
		!strings.Contains(string(woke["sessions"]), `"attention":"paused"`) {
		t.Fatalf("session snapshot should include pinned, attention, retry_plan: %s", woke["sessions"])
	}
	var keys []string
	if err := json.Unmarshal(woke["keys"], &keys); err != nil {
		t.Fatalf("keys: %s %v", woke["keys"], err)
	}
	for _, removed := range []string{"goals", "tasks", "requirements", "task_decisions"} {
		for _, k := range keys {
			if k == removed {
				t.Fatalf("automator.invoke snapshot must not carry %q, got keys %v", removed, keys)
			}
		}
	}
}

// TestAutomatorInvokeBuildsSnapshotAfterAcquiringSlot verifies that an automator.invoke call queued behind an
// in-flight plugin call snapshots the database only after acquiring the sidecar slot, so it never delivers a stale snapshot.
func TestAutomatorInvokeBuildsSnapshotAfterAcquiringSlot(t *testing.T) {
	d := startDemo(t)
	ctx := context.Background()
	teamID, _ := d.turnOn(t)

	// Hold the sidecar slot to simulate a concurrent plugin call in flight.
	d.sidecar.proc.slot <- struct{}{}
	if err := d.eng.Wake(ctx, "sd:auto", 7, teamID); err != nil {
		<-d.sidecar.proc.slot
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)

	// Record a second team session while the slot is still held.
	raceSess := &session.Session{WorkspaceID: 7, Role: "sd:worker", Status: session.Stopped}
	if err := d.st.CreateSession(ctx, raceSess); err != nil {
		<-d.sidecar.proc.slot
		t.Fatal(err)
	}
	if err := runstore.New(d.st).AddTeamSession(ctx, teamID, raceSess.ID, "worker:race", false); err != nil {
		<-d.sidecar.proc.slot
		t.Fatal(err)
	}

	// Release the slot so the queued wake call proceeds.
	<-d.sidecar.proc.slot

	waitUntil(t, "queued wake receives fresh snapshot including session created while slot was held", func() bool {
		rec := httptest.NewRecorder()
		d.mux.ServeHTTP(rec, httptest.NewRequest("GET", "/plugins/sd/workspaces/7/log", nil))
		var entries []struct {
			Rule     string                  `json:"rule"`
			Sessions []automator.SessionInfo `json:"sessions"`
		}
		if json.Unmarshal(rec.Body.Bytes(), &entries) != nil {
			return false
		}
		for _, e := range entries {
			if e.Rule != "wake" {
				continue
			}
			for _, s := range e.Sessions {
				if s.Label == "worker:race" {
					return true
				}
			}
		}
		return false
	})
}

// logEntry 是 testdata 插件记下的一次调用.
type logEntry struct {
	Rule      string `json:"rule"`
	Automator string `json:"automator"`
	Event     struct {
		ID        int64           `json:"id"`
		Source    string          `json:"source"`
		Kind      string          `json:"kind"`
		SessionID int64           `json:"session_id"`
		Payload   json.RawMessage `json:"payload"`
	} `json:"event"`
	Team struct {
		ID          int64  `json:"id"`
		WorkspaceID int64  `json:"workspace_id"`
		Name        string `json:"name"`
		Template    string `json:"template"`
	} `json:"team"`
	Sessions    []automator.SessionInfo `json:"sessions"`
	SessionRole string                  `json:"session_role"`
	Refused     string                  `json:"refused"`
	Tool        string                  `json:"tool"`
	Env         toolEnv                 `json:"env"`
}

type toolEnv struct {
	SessionID    int64   `json:"session_id"`
	WorkspaceID  int64   `json:"workspace_id"`
	Automator    *string `json:"automator"`
	TeamID       *int64  `json:"team_id"`
	TeamTemplate *string `json:"team_template"`
	Label        *string `json:"label"`
	hasOwnerKeys bool
}

func (e *toolEnv) UnmarshalJSON(raw []byte) error {
	type plain toolEnv
	if err := json.Unmarshal(raw, (*plain)(e)); err != nil {
		return err
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return err
	}
	_, a := keys["automator"]
	_, tid := keys["team_id"]
	_, tpl := keys["team_template"]
	_, l := keys["label"]
	e.hasOwnerKeys = a && tid && tpl && l
	return nil
}

// toolModel: 有 sd__whoami 可用时先调一次它, 拿到结果就结束这一轮.
type toolModel struct{ n atomic.Int64 }

func (*toolModel) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Model: "fake", Window: 200_000}, nil
}

func (*toolModel) Fallback(context.Context, loop.Profile, error, int) (loop.Profile, string, bool) {
	return loop.Profile{}, "", false
}

func (m *toolModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if n := len(req.Messages); n > 0 {
		for _, part := range req.Messages[n-1].Parts {
			if part.Type == "tool_result" {
				return loop.Reply{Stop: "end", Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
			}
		}
	}
	for _, spec := range req.Tools {
		if spec.Name == "sd__whoami" {
			id := fmt.Sprintf("t%d", m.n.Add(1))
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{{Type: "tool_call", ToolUseID: id, Name: spec.Name, Input: json.RawMessage(`{}`)}}}, nil
		}
	}
	return loop.Reply{Stop: "end", Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
}

type noWorkspace struct{}

func (noWorkspace) Root() *fsx.Root           { return nil }
func (noWorkspace) Ocellus() *fsx.Root        { return nil }
func (noWorkspace) OcellusPath(string) string { return "" }
func (noWorkspace) Box() *sandbox.Box         { return nil }
func (noWorkspace) Files() fsx.FS             { return nil }
func (noWorkspace) Fetch(ctx context.Context, url string) (*web.Page, error) {
	return web.Get(ctx, url)
}

type noWorkspaces struct{}

func (noWorkspaces) Open(context.Context, int64) (tool.Workspace, error)         { return noWorkspace{}, nil }
func (noWorkspaces) Dir(int64) string                                            { return "/tmp/ocellus-test-ws" }
func (noWorkspaces) Environment(int64) string                                    { return "" }
func (noWorkspaces) WorkspaceNote(int64) string                                  { return "" }
func (noWorkspaces) Files(context.Context, int64, bool) (fsx.FS, error)          { return nil, nil }
func (noWorkspaces) OcellusRoot(context.Context, int64, bool) (*fsx.Root, error) { return nil, nil }
func (noWorkspaces) OcellusPath(int64, string) string                            { return "" }
func (noWorkspaces) Reap(context.Context, int64, string) error                   { return nil }

// testStore 在临时库上开 Agent 的 store, 每次从空库开始; 同时返回库的连接池给测试数行.
func testStore(t *testing.T) (*store.Store, *sql.DB) {
	t.Helper()
	db := storetest.Open(t)
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	return st, db
}

func countRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func waitUntil(t *testing.T, what string, cond func() bool) {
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
