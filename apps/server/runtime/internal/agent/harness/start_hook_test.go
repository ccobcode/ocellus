package harness

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 会话开始的 hook 补的上下文记在会话上, 不在执行单元里: 第一轮还没开出来进程就关了; 重启之后这一轮照常开跑, SessionStart 不再触发,
// 它补的上下文照样在上下文开头.
func TestSessionStartDoesNotFireAgainAfterARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	var fired atomic.Int32
	start := hook.Hook{Name: "count", Event: hook.SessionStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		fired.Add(1)
		return contextOut(hook.SessionStart, "the project uses tabs"), nil
	}}
	cat := testCatalog{"chat": mkRole("chat")}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("never"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.RegisterHook(start); err != nil {
		t.Fatal(err)
	}
	first.seams.beforeBegin = func(int64) { // 过完会话开始的 hook, 开跑之前进程关闭
		go first.Close(ctx)
		waitFor(t, "the harness is closing", first.isClosed)
	}
	s, err := first.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first harness stops without beginning the round", func() bool {
		cur, _ := st.Session(ctx, s.ID)
		return first.isClosed() && !first.hasUnit(s.ID) && cur.Round == 0
	})
	if n := fired.Load(); n != 1 {
		t.Fatalf("SessionStart fired once before the shutdown: %d", n)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("answered"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.RegisterHook(start); err != nil {
		t.Fatal(err)
	}
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: second, st: st}
	if done := e.waitRoundsDone(t, s.ID, 1); done.EndReason != "natural" {
		t.Fatalf("the first round runs after the restart: %+v", done)
	}
	if n := fired.Load(); n != 1 {
		t.Fatalf("SessionStart fires once per session, across restarts: %d", n)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "the project uses tabs") {
		t.Fatalf("the recorded start context opens the context:\n%s", h)
	}
}
