package agent

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	return storetest.Open(t)
}

// teamOf 读工作空间里 Automator 的团队 (Teams 物化全部可用团队); template 为空时取它的第一个.
func teamOf(t *testing.T, m *Module, workspaceID int64, automatorID, template string) automator.TeamView {
	t.Helper()
	teams, err := m.Engine.Teams(context.Background(), workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range teams {
		if v.AutomatorID == automatorID && (template == "" || v.Template == template) {
			return v
		}
	}
	t.Fatalf("workspace %d has no team of %s %q: %+v", workspaceID, automatorID, template, teams)
	return automator.TeamView{}
}

// wakeTeam 为团队排一个 wake 事件.
func wakeTeam(t *testing.T, m *Module, v automator.TeamView) {
	t.Helper()
	if err := m.Engine.Wake(context.Background(), v.AutomatorID, v.WorkspaceID, v.ID); err != nil {
		t.Fatal(err)
	}
}

// 关闭时引擎只用期限的一部分 (有上界), 保证 Harness 有时间把已跑完的结果落库.
func TestEngineShutdownGetsOnlyAShareOfTheDeadline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ectx, ecancel := engineShutdownCtx(ctx)
	defer ecancel()
	dl, ok := ectx.Deadline()
	if !ok || time.Until(dl) > 5*time.Second+100*time.Millisecond || time.Until(dl) < 3*time.Second {
		t.Fatalf("引擎应只拿到剩余期限的一半: %v", time.Until(dl))
	}
	// 没有期限: 有上界.
	nctx, ncancel := engineShutdownCtx(context.Background())
	defer ncancel()
	dl, ok = nctx.Deadline()
	if !ok || time.Until(dl) > maxEngineShutdown+time.Second {
		t.Fatalf("没有期限时引擎的关闭也要有上界: %v %v", ok, time.Until(dl))
	}
	// 期限很长: 仍受上界约束.
	lctx, lcancel := context.WithTimeout(context.Background(), time.Hour)
	defer lcancel()
	ectx2, ecancel2 := engineShutdownCtx(lctx)
	defer ecancel2()
	dl, _ = ectx2.Deadline()
	if time.Until(dl) > maxEngineShutdown+time.Second {
		t.Fatalf("引擎的关闭上界: %v", time.Until(dl))
	}
}
