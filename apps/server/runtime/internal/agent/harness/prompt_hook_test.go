package harness

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// UserPromptSubmit 的结果记在输入上, 不在执行单元里: 输入过了 hook, 这一轮还没开出来进程就关了; 重启之后 (同一个库上的新 Harness)
// 这条输入照常开跑, hook 不再触发, 它补的上下文照样交给模型.
func TestUserPromptSubmitDoesNotFireAgainAfterARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	var fired atomic.Int32
	submit := hook.Hook{Name: "count", Event: hook.UserPromptSubmit, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		fired.Add(1)
		return contextOut(hook.UserPromptSubmit, "remember the hook"), nil
	}}
	cat := testCatalog{"chat": mkRole("chat")}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("never"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	if err := first.RegisterHook(submit); err != nil {
		t.Fatal(err)
	}
	first.seams.beforeBegin = func(int64) { // 过完 hook, 开跑之前进程关闭: 输入留在队列里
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
		t.Fatalf("the hook fired once before the shutdown: %d", n)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: okModel("answered"), Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.RegisterHook(submit); err != nil {
		t.Fatal(err)
	}
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: second, st: st}
	if done := e.waitRoundsDone(t, s.ID, 1); done.EndReason != "natural" {
		t.Fatalf("the input runs after the restart: %+v", done)
	}
	if n := fired.Load(); n != 1 {
		t.Fatalf("UserPromptSubmit fires once per input, across restarts: %d", n)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "remember the hook") || !strings.Contains(h, "answered") {
		t.Fatalf("the recorded hook context reaches the model:\n%s", h)
	}
}
