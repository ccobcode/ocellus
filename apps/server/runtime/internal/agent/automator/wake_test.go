package automator_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// 插件路由请求唤醒: 开着的开关排一个 wake 事件 (先持久化, 带 id), 投给订阅了唤醒的规则; 关着, 还没有开关, 都忽略;
// 别的工作空间的开关不受影响; 没有这个 Automator 报 ErrNotFound.
func TestWakeQueuesAnEventForAnEnabledSwitchOnly(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	type woke struct {
		ID        int64
		Source    string
		Workspace int64
	}
	got := make(chan woke, 4)
	p := probe{name: "wk", rules: []automator.Rule{{Name: "wake", On: automator.OnWake(),
		Do: func(_ context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			got <- woke{ev.ID, ev.Source, s.Team().WorkspaceID}
			return nil, nil
		}}}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	ensureTeam(t, eng, 7, "wk:flow")

	for _, ws := range []int64{8, 9, 7} {
		if err := eng.Wake(ctx, "wk:flow", ws, 0); err != nil {
			t.Fatal(err)
		}
	}
	w := waitCh(t, got)
	if w.ID <= 0 || w.Source != automator.SourceWake || w.Workspace != 7 {
		t.Fatalf("唤醒投给工作空间 7 的团队: %+v", w)
	}
	select {
	case w := <-got:
		t.Fatalf("没有团队的工作空间都忽略: %+v", w)
	case <-time.After(500 * time.Millisecond):
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_events WHERE source='wake'`); n != 0 {
		t.Fatalf("只排了一个, 已经处理完: %d", n)
	}
	if err := eng.Wake(ctx, "wk:nope", 7, 0); !errors.Is(err, automator.ErrNotFound) {
		t.Fatalf("没有这个 Automator: %v", err)
	}
}
