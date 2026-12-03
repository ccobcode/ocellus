package api

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// choiceHarness 记下建会话的参数, 认得 known 里的模型, 改模型与推理时什么也不做. 会话 7 是顶层的 Agent 会话, 8 是它的子会话,
// 9 是 Automator 拉起的插件 Role 的顶层会话.
type choiceHarness struct {
	harnessAPI
	known   map[string]bool
	created []harness.CreateParams
}

func (c *choiceHarness) CreateSession(_ context.Context, p harness.CreateParams) (*session.Session, error) {
	c.created = append(c.created, p)
	return &session.Session{ID: int64(len(c.created)), WorkspaceID: p.WorkspaceID, Role: p.Role}, nil
}
func (c *choiceHarness) CheckModel(_ context.Context, model string) error {
	if !c.known[model] {
		return fmt.Errorf("%w: %q", harness.ErrNoSuchModel, model)
	}
	return nil
}
func (c *choiceHarness) Session(_ context.Context, id int64) (*session.Session, error) {
	parent := int64(7)
	switch id {
	case 8:
		return &session.Session{ID: id, WorkspaceID: 1, Role: "agent", ParentSessionID: &parent, RootSessionID: 7, Depth: 1}, nil
	case 9:
		return &session.Session{ID: id, WorkspaceID: 1, Role: "motive:planner", RootSessionID: 9}, nil
	}
	return &session.Session{ID: id, WorkspaceID: 1, Role: "agent", RootSessionID: id}, nil
}
func (c *choiceHarness) SetModel(context.Context, int64, string) error    { return nil }
func (c *choiceHarness) SetThinking(context.Context, int64, string) error { return nil }
func (c *choiceHarness) SetEffort(context.Context, int64, string) error   { return nil }

// 新建会话的模型与推理一项一项定: 这次在新会话里选的 > 偏好里上次选的 > 跟随 Role. 这次选的 (含空串, 选了跟随 Role) 与改顶层 Agent 会话时选的
// 都记进偏好; 记下的模型已不在时不用; 这次选的模型不在时 400, 不建会话.
func TestNewSessionsTakeTheModelTheUserLastChose(t *testing.T) {
	hs := &choiceHarness{known: map[string]bool{"m2": true, "m3": true}}
	prefs := &memConfig{}
	h := newHandler(t, Deps{Harness: hs, LookupWorkspace: workspaces(1), Config: prefs})
	create := func(body string) config.Choice {
		t.Helper()
		if w := do(h, "POST", "/sessions", body); w.Code != http.StatusCreated {
			t.Fatalf("%s: %d %s", body, w.Code, w.Body.String())
		}
		p := hs.created[len(hs.created)-1]
		return config.Choice{Model: p.Model, Thinking: p.Thinking, Effort: p.Effort}
	}
	choice := func(m, th, ef string) config.Choice { return config.Choice{Model: m, Thinking: th, Effort: ef} }

	if got := create(`{"workspace_id":1,"role":"agent"}`); got != choice("", "", "") {
		t.Fatalf("没选过时跟随 Role: %+v", got)
	}
	if got := create(`{"workspace_id":1,"role":"agent","model":"m2","effort":"high"}`); got != choice("m2", "", "high") {
		t.Fatalf("这次选的: %+v", got)
	}
	if got := prefs.prefs.Choice; got != choice("m2", "", "high") {
		t.Fatalf("选的记进偏好: %+v", got)
	}
	if got := create(`{"workspace_id":1,"role":"agent"}`); got != choice("m2", "", "high") {
		t.Fatalf("下次新建用记下的: %+v", got)
	}

	if w := do(h, "PATCH", "/sessions/7", `{"model":"m3","thinking":"enabled"}`); w.Code != http.StatusOK {
		t.Fatalf("改会话: %d %s", w.Code, w.Body.String())
	}
	if got := prefs.prefs.Choice; got != choice("m3", "enabled", "high") {
		t.Fatalf("改顶层 Agent 会话时选的也记下: %+v", got)
	}

	delete(hs.known, "m3")
	if got := create(`{"workspace_id":1,"role":"agent"}`); got != choice("", "enabled", "high") {
		t.Fatalf("记下的模型已不在时跟随 Role: %+v", got)
	}

	n := len(hs.created)
	if w := do(h, "POST", "/sessions", `{"workspace_id":1,"role":"agent","model":"nope"}`); w.Code != http.StatusBadRequest || len(hs.created) != n {
		t.Fatalf("选的模型不在: %d %s, 建了 %d 个", w.Code, w.Body.String(), len(hs.created)-n)
	}

	if got := create(`{"workspace_id":1,"role":"agent","model":"","thinking":"","effort":""}`); got != choice("", "", "") {
		t.Fatalf("选了跟随 Role: %+v", got)
	}
	if got := prefs.prefs.Choice; got != choice("", "", "") {
		t.Fatalf("三项都选跟随 Role 时记下的也是跟随: %+v", got)
	}
}

// 偏好只记顶层的 Agent 会话: 改子会话或 Automator 拉起的插件 Role 会话的模型与推理照常生效, 不改偏好.
func TestOnlyTopLevelAgentSessionsRecordTheChoice(t *testing.T) {
	hs := &choiceHarness{known: map[string]bool{"m2": true}}
	prefs := &memConfig{}
	h := newHandler(t, Deps{Harness: hs, LookupWorkspace: workspaces(1), Config: prefs})
	for _, id := range []string{"8", "9"} {
		if w := do(h, "PATCH", "/sessions/"+id, `{"model":"m2","effort":"high"}`); w.Code != http.StatusOK {
			t.Fatalf("改会话 %s: %d %s", id, w.Code, w.Body.String())
		}
	}
	if got := prefs.prefs.Choice; got != (config.Choice{}) {
		t.Fatalf("子会话与插件 Role 的会话不记: %+v", got)
	}
	if w := do(h, "PATCH", "/sessions/7", `{"effort":"high"}`); w.Code != http.StatusOK {
		t.Fatalf("改会话 7: %d %s", w.Code, w.Body.String())
	}
	if got := prefs.prefs.Choice; got != (config.Choice{Effort: "high"}) {
		t.Fatalf("顶层 Agent 会话只记选了的那项: %+v", got)
	}
}
