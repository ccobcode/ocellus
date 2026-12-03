package automator_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// 事件在工作空间删除之前排进事件表, 轮到处理时工作空间已经没了: start_session 不建会话 (也不把清掉的 Workspace 又建回来), 是永久错误,
// 不重试规则, 事件照常处理完.
func TestAnActionForAnAlreadyDeletedWorkspaceDoesNotCreateASession(t *testing.T) {
	defer automator.SetRetry(2, 5*time.Millisecond)()
	st, ctx, db := setup(t), context.Background(), rawDB(t)
	var gone atomic.Bool
	var calls atomic.Int32
	p := probe{name: "pg", rules: []automator.Rule{{Name: "go", On: automator.OnDomain("t.go"),
		Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			calls.Add(1)
			return []automator.Action{{Type: automator.ActionStartSession, Label: "w" + string(rune('0'+seqOf(ev))), Role: "pg:worker", Input: "go"}}, nil
		}}}}
	h, eng := startWith(t, st, p, func(e *automator.Engine) {
		e.LookupWorkspace = func(context.Context, int64) (automator.WorkspaceInfo, error) {
			return automator.WorkspaceInfo{Exists: !gone.Load()}, nil
		}
	})
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "pg:flow")
	eng.Ingest("t.go", map[string]int64{"N": 1, "workspace_id": 7})
	waitFor(t, "工作空间还在时建了会话", func() bool { return countRows(t, db, `SELECT count(*) FROM agent_sessions`) == 1 })

	gone.Store(true)
	eng.Ingest("t.go", map[string]int64{"N": 2, "workspace_id": 7})
	waitFor(t, "工作空间已删时的事件处理完", func() bool { return calls.Load() == 2 && pendingEvents(t, db) == 0 })
	if n := countRows(t, db, `SELECT count(*) FROM agent_sessions`); n != 1 {
		t.Fatalf("工作空间已删之后没有再建会话: %d", n)
	}
	if calls.Load() != 2 {
		t.Fatalf("工作空间已删是永久错误, 不重试规则: %d", calls.Load())
	}
}
