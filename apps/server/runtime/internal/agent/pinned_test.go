package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// pinBoard 声明一个 Automator: 开关打开时建一个置顶的 planner 和一个不置顶的任务会话 (都没有输入, 不跑轮).
type pinBoard struct{}

func (pinBoard) ID() string { return "board" }

func (pinBoard) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "planner", Prompt: "plan"})
	r.AddRole(role.Role{Name: "worker", Prompt: "work"})
	planner := automator.Action{Type: automator.ActionStartSession, Label: "planner", Role: r.RoleName("planner"), Title: "计划", Pinned: new(true)}
	r.AddAutomator(automator.Automator{ID: "flow", Rules: []automator.Rule{{Name: "on", On: automator.OnWake(),
		Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			return []automator.Action{planner, {Type: automator.ActionStartSession, Label: "task:1", Role: r.RoleName("worker"), Title: "任务"}}, nil
		}}}})
	return nil
}

// 会话接口带着置顶: Automator start_session 时声明的为 true, 没声明的为 false, 子会话随顶层会话; 不属于 Automator 的会话为 null.
func TestSessionsCarryThePinnedFlagOfTheirAutomator(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: t.TempDir()}
	m, err := New(ctx, Deps{DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{pinBoard{}}, nil),
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) { return WorkspaceInfo{Exists: id == 7}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close(ctx)
	req := moduleRequester(t, m)

	tm := teamOf(t, m, 7, "board:flow", "")
	wakeTeam(t, m, tm)
	type item struct {
		ID          int64   `json:"id"`
		Title       string  `json:"title"`
		TitleManual bool    `json:"title_manual"`
		Label       *string `json:"label"`
		Pinned      *bool   `json:"pinned"`
	}
	topLevel := func() map[string]item {
		t.Helper()
		_, data := req("GET", "/sessions?workspace_id=7&top_level=true", nil)
		var page struct {
			Items []item `json:"items"`
		}
		if err := json.Unmarshal(data, &page); err != nil {
			t.Fatalf("%s: %v", data, err)
		}
		out := map[string]item{}
		for _, s := range page.Items {
			out[s.Title] = s
		}
		return out
	}
	waitUntil(t, "开关打开建了两个会话", func() bool { return len(topLevel()) == 2 })
	if code, data := req("POST", "/sessions", map[string]any{"workspace_id": 7, "title": "自由"}); code != http.StatusCreated {
		t.Fatalf("用户直接开的会话: %d %s", code, data)
	}
	got := topLevel()
	planner, task, free := got["计划"], got["任务"], got["自由"]
	if planner.Pinned == nil || !*planner.Pinned || !planner.TitleManual || task.Pinned == nil || *task.Pinned || task.TitleManual || free.ID == 0 || free.Pinned != nil || free.Label != nil {
		t.Fatalf("会话列表里的置顶: planner %+v, 任务 %+v, 自由 %+v", planner, task, free)
	}

	child := &session.Session{WorkspaceID: 7, ParentSessionID: &planner.ID, RootSessionID: planner.ID, Depth: 1, Role: "board:worker", Status: session.Stopped}
	if err := m.Store.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{planner.ID, child.ID} {
		code, data := req("GET", "/sessions/"+itoa(id), nil)
		var detail item
		if err := json.Unmarshal(data, &detail); code != http.StatusOK || err != nil || detail.Pinned == nil || !*detail.Pinned || detail.Label == nil || *detail.Label != "planner" {
			t.Fatalf("会话 #%d 的详情 (子会话随顶层会话): %d %s", id, code, data)
		}
	}
}
