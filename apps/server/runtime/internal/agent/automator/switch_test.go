package automator_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// All declared teams are always available in every non-system workspace;
// Teams() auto-materializes stable ids per (workspace_id, automator_id, template).
func TestAlwaysOnWorkspaceTeamsAreAutoMaterialized(t *testing.T) {
	st, ctx := setup(t), context.Background()
	h, eng := startModel(t, st, fakeModel{}, listPlugin{}, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()

	cat := eng.Catalog(ctx)
	if len(cat) != 2 || cat[0].AutomatorID != "lst:a" || cat[1].AutomatorID != "lst:b" {
		t.Fatalf("catalog: %+v", cat)
	}
	list1, err := eng.Teams(ctx, 7)
	if err != nil || len(list1) != 2 || list1[0].AutomatorID != "lst:a" || list1[1].AutomatorID != "lst:b" || !list1[0].Available {
		t.Fatalf("workspace 7 teams: %+v %v", list1, err)
	}
	list2, err := eng.Teams(ctx, 7)
	if err != nil || len(list2) != 2 || list2[0].ID != list1[0].ID || list2[1].ID != list1[1].ID {
		t.Fatalf("stable team ids on repeated Teams(): %+v vs %+v (%v)", list2, list1, err)
	}
	ws8, err := eng.Teams(ctx, 8)
	if err != nil || len(ws8) != 2 || ws8[0].ID == list1[0].ID {
		t.Fatalf("separate workspace gets its own team ids: %+v %v", ws8, err)
	}
	if _, err := eng.Teams(ctx, 0); !errors.Is(err, automator.ErrInvalid) {
		t.Errorf("missing workspace: %v", err)
	}
}

// 宿主重启: 团队保持稳定记录; 重启时 Harness 为被中断的轮补发的 Stop (结束原因 restart) 不派给规则,
// 被打断的轮由 Automator 按事实处理.
func TestTeamsSurviveRestartAndRestartStopIsNotDelivered(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var stops, wakes atomic.Int32
	p := probe{name: "rs", rules: []automator.Rule{
		{Name: "wake", On: automator.OnWake(), Do: func(_ context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			if wakes.Add(1) == 1 {
				return []automator.Action{{Type: automator.ActionStartSession, Label: "w", Role: "rs:worker", Input: "go"}}, nil
			}
			return nil, nil
		}},
		{Name: "stop", On: automator.OnHook(string(hook.Stop)), Do: counting(&stops)},
	}}
	h1, eng1 := startModel(t, st, blockModel{}, p, nil)
	sw := turnOn(t, eng1, 7, "rs:flow")
	var w int64
	waitFor(t, "会话在跑", func() bool {
		if w = labelSession(t, st, sw.ID, "w"); w == 0 {
			return false
		}
		s, _ := h1.Session(ctx, w)
		return s.Status == session.Running && !s.Queued()
	})
	eng1.Shutdown(ctx)
	h1.Close(ctx)

	h2, eng2 := startModel(t, st, fakeModel{}, p, nil)
	defer func() { eng2.Shutdown(ctx); h2.Close(ctx) }()
	waitFor(t, "被中断的轮矫正完, 事件处理完", func() bool {
		s, _ := h2.Session(ctx, w)
		return s.Status == session.Stopped && pendingEvents(t, db) == 0
	})
	if s, _ := h2.Session(ctx, w); s.EndReason != "restart" {
		t.Fatalf("被重启打断的轮记为 restart: %+v", s)
	}
	if stops.Load() != 0 {
		t.Fatalf("重启补发的 Stop 不派给规则: %d", stops.Load())
	}
	if err := eng2.Wake(ctx, "rs:flow", 7, 0); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "重启后照常投递", func() bool { return wakes.Load() == 2 })
}

// 工作空间不存在时不返回团队; 存在的工作空间照常收到唤醒事件.
func TestWorkspaceValidation(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var delivered atomic.Int32
	p := probe{name: "sys", rules: []automator.Rule{
		{Name: "wake", On: automator.OnWake(), Do: counting(&delivered)},
	}}
	h, eng := startWith(t, st, p, func(e *automator.Engine) {
		e.LookupWorkspace = func(_ context.Context, id int64) (automator.WorkspaceInfo, error) {
			return automator.WorkspaceInfo{Exists: id == 7}, nil
		}
	})
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	if _, err := eng.Teams(ctx, 9); !errors.Is(err, automator.ErrNoSuchWorkspace) {
		t.Fatalf("不存在的工作空间: %v", err)
	}
	turnOn(t, eng, 7, "sys:flow")
	waitFor(t, "工作空间照常收到唤醒事件", func() bool { return delivered.Load() == 1 })
}

// listPlugin 声明两个 Automator (带描述与 roles).
type listPlugin struct{}

func (listPlugin) ID() string { return "lst" }
func (listPlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "planner", Prompt: "p"})
	r.AddAutomator(automator.Automator{ID: "b", Name: "Beta", Description: "推进目标", Roles: []string{r.RoleName("planner")},
		Rules: []automator.Rule{{Name: "wake", On: automator.OnWake(), Do: actions()}}})
	r.AddAutomator(automator.Automator{ID: "a", Name: "Alpha"})
	return nil
}
