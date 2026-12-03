package automator_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// gonePlugin: 两个 Automator, doomed 可以在"升级"时去掉; 开关打开时各建一个会话. kept 订阅 Stop (退役的 Stop 因此写进事件表).
type gonePlugin struct{ withDoomed bool }

func (gonePlugin) ID() string { return "gone" }

func (p gonePlugin) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "worker", Prompt: "I work"})
	begin := []automator.Rule{{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "gone:worker", Input: "go"})}}
	r.AddAutomator(automator.Automator{ID: "kept", Rules: append(begin, automator.Rule{Name: "stop", On: automator.OnHook("Stop"), Do: actions()})})
	if p.withDoomed {
		r.AddAutomator(automator.Automator{ID: "doomed", Rules: begin})
	}
	return nil
}

// 归属记录不随会话删除: 升级后 id 不再被声明的 Automator 名下, 会话行已经删了的不在交给 Harness 的退役名单里 (没有什么可停, 可标只读) ——
// 判断会话还在不在经 Harness API, 归属记录里仍列着它.
func TestARemovedAutomatorsDeletedSessionsAreNotRetired(t *testing.T) {
	st, ctx := setup(t), context.Background()
	h1, eng1 := startModel(t, st, blockModel{}, gonePlugin{withDoomed: true}, nil)
	deletedSw := turnOn(t, eng1, 7, "gone:doomed")
	liveSw := turnOn(t, eng1, 8, "gone:doomed")
	var deleted, live int64
	waitFor(t, "两个开关各建了会话", func() bool {
		deleted, live = labelSession(t, st, deletedSw.ID, "w"), labelSession(t, st, liveSw.ID, "w")
		return deleted > 0 && live > 0
	})
	if err := h1.Delete(ctx, deleted); err != nil {
		t.Fatal(err)
	}
	eng1.Shutdown(ctx)
	h1.Close(ctx)

	h2, eng2 := newStackWith(t, st, fakeModel{}, gonePlugin{withDoomed: false})
	defer func() { eng2.Shutdown(ctx); h2.Close(ctx) }()
	listed, err := runstore.New(st).GoneSessions(ctx, []string{"gone:kept"})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[int64]bool{}
	for _, g := range listed {
		ids[g.SessionID] = true
	}
	if !ids[deleted] || !ids[live] {
		t.Fatalf("归属记录里两个会话都列着 (会话行删了归属还在): %v", ids)
	}
	retired, err := eng2.RetiredSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := retired[live]; !ok || len(retired) != 1 {
		t.Fatalf("退役名单只有还在的会话 #%d: %v", live, retired)
	}
}

// 升级后 id 不再被声明的 Automator: 重启矫正时它的开关名下的会话被 stop (结束原因 Automator 已不存在, 和 Role 已不存在同等对待),
// 之后只读 —— 历史可查, 新输入被拒绝并说明原因; 别的 Automator 的会话不受影响. 它的开关保留, 工作空间的开关列表里不再列它.
func TestARemovedAutomatorsSessionsAreStoppedAndReadOnlyAfterARestart(t *testing.T) {
	st, ctx := setup(t), context.Background()
	h1, eng1 := startModel(t, st, blockModel{}, gonePlugin{withDoomed: true}, nil)
	doomedSw := turnOn(t, eng1, 7, "gone:doomed")
	keptSw := turnOn(t, eng1, 7, "gone:kept")
	var doomed, kept int64
	waitFor(t, "两个会话都在执行中", func() bool {
		doomed, kept = labelSession(t, st, doomedSw.ID, "w"), labelSession(t, st, keptSw.ID, "w")
		if doomed == 0 || kept == 0 {
			return false
		}
		a, _ := h1.Session(ctx, doomed)
		b, _ := h1.Session(ctx, kept)
		return a.Status == session.Running && b.Status == session.Running && !a.Queued() && !b.Queued()
	})
	eng1.Shutdown(ctx) // 进程结束: 两个会话都停在执行中
	h1.Close(ctx)

	// 升级: doomed 这个 Automator 不再被声明. (不起引擎: Stop 事件在表里留着可查)
	h2, eng2 := newStackWith(t, st, fakeModel{}, gonePlugin{withDoomed: false})
	defer func() { eng2.Shutdown(ctx); h2.Close(ctx) }()
	if err := eng2.Register(); err != nil {
		t.Fatal(err)
	}
	retired, err := eng2.RetiredSessions(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h2.Recover(ctx, retired); err != nil {
		t.Fatal(err)
	}
	got, _ := h2.Session(ctx, doomed)
	if got.Status != session.Stopped || got.EndReason != "retired" || got.Stopping() {
		t.Fatalf("Automator 已不存在的会话应被 stop, 结束原因 retired: %+v", got)
	}
	if n := countRows(t, rawDB(t), `SELECT count(*) FROM agent_events WHERE kind='Stop' AND session_id=$1`, doomed); n != 1 {
		t.Fatalf("the retired session has one Stop event: %d", n)
	}
	if other, _ := h2.Session(ctx, kept); other.EndReason == "retired" {
		t.Fatalf("还在声明的 Automator 的会话不受影响: %+v", other)
	}
	if _, err := h2.History(ctx, doomed, -1, 10); err != nil {
		t.Fatalf("历史应可查: %v", err)
	}
	err = h2.Send(ctx, doomed, harness.SendParams{Text: "anyone there?"})
	if !errors.Is(err, harness.ErrReadOnly) || !strings.Contains(err.Error(), "orchestrator_gone") {
		t.Fatalf("新输入应被拒绝并带上原因的代码: %v", err)
	}
	if err := h2.Send(ctx, kept, harness.SendParams{Text: "still here"}); err != nil {
		t.Fatalf("还在声明的 Automator 的会话照常接收输入: %v", err)
	}
	if teamOf(t, st, 7, "gone:doomed").AutomatorID != "gone:doomed" {
		t.Fatal("不再声明的 Automator 的团队保留原状")
	}
	if list, _ := eng2.Teams(ctx, 7); len(list) != 2 || !list[0].Available || list[0].AutomatorID != "gone:kept" || list[1].Available || list[1].AutomatorID != "gone:doomed" {
		t.Fatalf("团队列表将可用团队排在前, 已卸载的团队标记为 unavailable: %+v", list)
	}
}
