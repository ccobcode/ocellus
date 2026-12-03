package automator_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
)

// 团队为一个 Role 预设的模型与推理是它此后为这个 Role 新开的顶层会话的初始值; 只收团队的 Role 与认得的推理参数, 三项都空的不存.
func TestRoleOverridesPresetTheSessionsATeamStarts(t *testing.T) {
	st, ctx := setup(t), context.Background()
	p := probe{name: "pre", rules: []automator.Rule{
		{Name: "go", On: automator.OnDomain("t.go"), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "pre:worker", Title: "w"})},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	team := turnOn(t, eng, 7, "pre:flow")

	for name, c := range map[string]struct {
		workspace int64
		overrides map[string]runstore.RoleOverride
		want      error
	}{
		"不是团队的 Role":  {7, map[string]runstore.RoleOverride{"pre:other": {Model: "m"}}, automator.ErrInvalid},
		"不认的思考模式":     {7, map[string]runstore.RoleOverride{"pre:worker": {Thinking: "maybe"}}, automator.ErrInvalid},
		"不认的推理强度":     {7, map[string]runstore.RoleOverride{"pre:worker": {Effort: "huge"}}, automator.ErrInvalid},
		"团队不在这个工作空间里": {8, map[string]runstore.RoleOverride{}, automator.ErrNotFound},
	} {
		if _, err := eng.SetRoleOverrides(ctx, c.workspace, team.ID, c.overrides); !errors.Is(err, c.want) {
			t.Fatalf("%s: %v, 想要 %v", name, err, c.want)
		}
	}

	want := runstore.RoleOverride{Model: "m-x", Thinking: "enabled", Effort: "high"}
	v, err := eng.SetRoleOverrides(ctx, 7, team.ID, map[string]runstore.RoleOverride{"pre:worker": {Model: " m-x ", Thinking: "enabled", Effort: "high"}})
	if err != nil || len(v.RoleOverrides) != 1 || v.RoleOverrides["pre:worker"] != want {
		t.Fatalf("存预设: %+v %v", v.RoleOverrides, err)
	}
	if teams, err := eng.Teams(ctx, 7); err != nil || len(teams) != 1 || teams[0].RoleOverrides["pre:worker"] != want {
		t.Fatalf("列团队带着预设: %+v %v", teams, err)
	}

	eng.Ingest("t.go", map[string]int64{"workspace_id": 7})
	var id int64
	waitFor(t, "团队为 pre:worker 开了会话", func() bool { id = labelSession(t, st, team.ID, "w"); return id > 0 })
	s, err := st.Session(ctx, id)
	if err != nil || s.Model != want.Model || s.Thinking != want.Thinking || s.Effort != want.Effort {
		t.Fatalf("新会话的模型与推理 %q %q %q (%v), 想要预设的 %+v", s.Model, s.Thinking, s.Effort, err, want)
	}

	if v, err := eng.SetRoleOverrides(ctx, 7, team.ID, map[string]runstore.RoleOverride{"pre:worker": {}}); err != nil || len(v.RoleOverrides) != 0 {
		t.Fatalf("三项都空的不存: %+v %v", v.RoleOverrides, err)
	}
}
