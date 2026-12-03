package plugin

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// demo runs testdata/switchdemo on a full Harness + Automator Engine + plugin HTTP mux stack.
type demo struct {
	st      *store.Store
	db      *sql.DB
	h       *harness.Harness
	eng     *automator.Engine
	mux     *http.ServeMux
	sidecar *Sidecar
}

func startDemo(t *testing.T) *demo {
	t.Helper()
	st, db := testStore(t)
	ctx := context.Background()
	p, err := Load(ctx, "testdata/switchdemo", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	d := &demo{st: st, db: db, mux: http.NewServeMux(), sidecar: p}
	opts := Options{Host: &contrib.EngineHost{Engine: func() *automator.Engine { return d.eng }, Artifacts: st}}
	reg := registry(t)
	cat, automators, err := AssembleWith(opts, reg, p)
	if err != nil {
		t.Fatal(err)
	}
	d.h = harness.New(harness.Deps{Store: st, Tools: reg, Catalog: cat, Model: &toolModel{}, Workspaces: noWorkspaces{}, Config: harness.DefaultConfig()})
	if d.eng, err = automator.NewEngine(st, d.h, automators...); err != nil {
		t.Fatal(err)
	}
	if err := d.eng.Register(); err != nil {
		t.Fatal(err)
	}
	if err := d.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := d.eng.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.eng.Shutdown(ctx); d.h.Close(ctx) })
	d.mux.Handle("/", cat)
	return d
}

func (d *demo) get(path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.mux.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

// entries reads the plugin's recorded calls (raw JSON objects).
func (d *demo) entries(t *testing.T) []map[string]json.RawMessage {
	t.Helper()
	rec := d.get("/plugins/sd/workspaces/7/log")
	var out []map[string]json.RawMessage
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("读插件的记录: %d %s", rec.Code, rec.Body.String())
	}
	return out
}

type demoStartEvent struct {
	WorkspaceID int64 `json:"workspace_id"`
	TeamID      int64 `json:"team_id"`
}

func (demoStartEvent) EventKind() string { return "demo.start" }

// demoTeam ensures workspace 7's teams exist (Teams materializes every available team) and returns sd:auto's.
func demoTeam(t *testing.T, eng *automator.Engine) automator.TeamView {
	t.Helper()
	teams, err := eng.Teams(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range teams {
		if v.AutomatorID == "sd:auto" {
			return v
		}
	}
	t.Fatalf("workspace 7 has no sd:auto team: %+v", teams)
	return automator.TeamView{}
}

// turnOn ensures workspace 7's team exists, fires demo.start, waits for planner round 1 to finish.
func (d *demo) turnOn(t *testing.T) (teamID, planner int64) {
	t.Helper()
	ctx := context.Background()
	tm := demoTeam(t, d.eng)
	d.eng.OnDomainEvent(demoStartEvent{WorkspaceID: 7, TeamID: tm.ID})
	waitUntil(t, "计划会话跑完一轮", func() bool {
		planner, _, _ = runstore.New(d.st).SessionOfLabel(ctx, tm.ID, "planner")
		if planner == 0 {
			return false
		}
		s, _ := d.h.Session(ctx, planner)
		return s.Round >= 1 && !s.InRound()
	})
	return tm.ID, planner
}

// Tool call records are readable from automator.invoke, tool.call, and http.handle with workspace scoping.
func TestPluginsReadASessionsToolCallsDuringEveryKindOfCall(t *testing.T) {
	d := startDemo(t)
	_, planner := d.turnOn(t)

	var done map[string]json.RawMessage
	waitUntil(t, "计划会话结束的调用读了工具调用记录", func() bool {
		for _, e := range d.entries(t) {
			if string(e["rule"]) == `"planner-done"` && done == nil {
				done = e
			}
		}
		return done != nil
	})
	var calls []harness.ToolCallRecord
	if err := json.Unmarshal(done["calls"], &calls); err != nil || len(calls) != 1 {
		t.Fatalf("invoke 读到的记录: %s %v", done["calls"], err)
	}
	c := calls[0]
	if c.SessionID != planner || c.Tool != "sd__whoami" || string(c.Input) != "{}" || c.Output != "ok" || c.Outcome != "ok" || c.Truncated ||
		!strings.HasPrefix(c.ToolUseID, "toolu_ocellus_") || c.ProviderID == "" || c.Seq <= 0 || c.At.IsZero() || c.Cursor == "" {
		t.Fatalf("一条记录: %+v", c)
	}
	var one harness.ToolCallRecord
	if err := json.Unmarshal(done["call"], &one); err != nil || one.ToolUseID != c.ToolUseID || one.Seq != c.Seq || one.Output != "ok" {
		t.Fatalf("toolCall 按 id 读到同一条: %s %v", done["call"], err)
	}
	var missing string
	_ = json.Unmarshal(done["missing"], &missing)
	if !strings.Contains(missing, "session #999999 does not exist") {
		t.Fatalf("不存在的会话: %q", missing)
	}

	var seen []string
	waitUntil(t, "两轮里各调一次工具", func() bool {
		seen = nil
		for _, e := range d.entries(t) {
			if string(e["tool"]) == `"whoami"` {
				seen = append(seen, string(e["seen"]))
			}
		}
		return len(seen) >= 2
	})
	if seen[0] != "0" || seen[1] != "1" {
		t.Fatalf("工具调用期间读到的条数: %v", seen)
	}

	rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/7/calls?session_id=%d", planner))
	var viaHTTP []harness.ToolCallRecord
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &viaHTTP) != nil || len(viaHTTP) < 1 || viaHTTP[0].ToolUseID != c.ToolUseID || viaHTTP[0].Cursor != c.Cursor {
		t.Fatalf("路由里读到的记录: %d %s", rec.Code, rec.Body.String())
	}
	rec = d.get(fmt.Sprintf("/plugins/sd/workspaces/7/calls?session_id=%d&tool_use_id=%s", planner, c.ToolUseID))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), c.ToolUseID) {
		t.Fatalf("路由里按 id 读: %d %s", rec.Code, rec.Body.String())
	}
	errOf := func(path string) string {
		rec := d.get(path)
		var body struct {
			Error string `json:"error"`
		}
		if rec.Code != 404 || json.Unmarshal(rec.Body.Bytes(), &body) != nil {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
		return body.Error
	}
	foreign := errOf(fmt.Sprintf("/plugins/sd/workspaces/8/calls?session_id=%d", planner))
	absent := errOf("/plugins/sd/workspaces/7/calls?session_id=999999")
	if strings.ReplaceAll(foreign, fmt.Sprint(planner), "N") != strings.ReplaceAll(absent, "999999", "N") || !strings.Contains(absent, "does not exist") {
		t.Fatalf("别的工作空间的会话与不存在的会话报同一个错: %q / %q", foreign, absent)
	}
	if got := errOf(fmt.Sprintf("/plugins/sd/workspaces/7/calls?session_id=%d&tool_use_id=nope", planner)); !strings.Contains(got, "nope") {
		t.Fatalf("会话里没有这次调用: %q", got)
	}
	if got := errOf(fmt.Sprintf("/plugins/sd/workspaces/7/calls?session_id=%d&after=bad", planner)); !strings.Contains(got, "cursor") {
		t.Fatalf("after 不是 cursor: %q", got)
	}
}

// Plugins can query session.usage, stop their own team sessions with session.stop, and notify workspace sessions with session.notify.
func TestPluginsUseSessionUsageStopAndNotifyCapabilities(t *testing.T) {
	d := startDemo(t)
	ctx := context.Background()
	_, planner := d.turnOn(t)
	userSess, err := d.h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "sd:worker"})
	if err != nil {
		t.Fatal(err)
	}

	// session.usage works for workspace 7, rejected for workspace 8.
	rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/7/session-ops?op=usage&session_id=%d", planner))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"input_tokens"`) {
		t.Fatalf("session.usage in workspace 7: %d %s", rec.Code, rec.Body.String())
	}
	if rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/8/session-ops?op=usage&session_id=%d", planner)); rec.Code == 200 {
		t.Fatalf("session.usage across workspaces must fail: %d %s", rec.Code, rec.Body.String())
	}

	// session.stop works for plugin-owned session, rejected for user session.
	if rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/7/session-ops?op=stop&session_id=%d", planner)); rec.Code != 200 {
		t.Fatalf("session.stop on own team session: %d %s", rec.Code, rec.Body.String())
	}
	if rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/7/session-ops?op=stop&session_id=%d", userSess.ID)); rec.Code == 200 {
		t.Fatalf("session.stop on user session must fail: %d %s", rec.Code, rec.Body.String())
	}

	// session.notify sends external input to a workspace session, rejected across workspaces.
	if rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/7/session-ops?op=notify&session_id=%d&text=done", userSess.ID)); rec.Code != 200 {
		t.Fatalf("session.notify in workspace 7: %d %s", rec.Code, rec.Body.String())
	}
	waitUntil(t, "user session ran after notification", func() bool {
		s, _ := d.h.Session(ctx, userSess.ID)
		return s != nil && s.Round >= 1 && !s.InRound()
	})
	if rec := d.get(fmt.Sprintf("/plugins/sd/workspaces/8/session-ops?op=notify&session_id=%d&text=nope", userSess.ID)); rec.Code == 200 {
		t.Fatalf("session.notify across workspaces must fail: %d %s", rec.Code, rec.Body.String())
	}
}
