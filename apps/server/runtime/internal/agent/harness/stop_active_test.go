package harness

import (
	"context"
	"slices"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// stop_hook_active 看这一轮的历史 (Stop hook 让它接着跑的那一段), 不在执行单元里: Stop hook 阻止过结束之后这一轮挂起, 重启之后续跑,
// 再想结束时 stop_hook_active 仍为 true, 只阻止一次的 hook 让它结束.
func TestStopHookActiveSurvivesASuspensionAndARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var active []bool
	stop := hook.Hook{Name: "once", Event: hook.Stop, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		mu.Lock()
		active = append(active, *in.StopHookActive)
		mu.Unlock()
		if !*in.StopHookActive {
			return blockOut("check the tests first"), nil
		}
		return hook.Output{}, nil
	}}
	script := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		switch step {
		case 0:
			return text("done"), nil
		case 1:
			return call("ask", "AskUserQuestion", questionInput), nil
		}
		return text("checked"), nil
	}}
	cat := testCatalog{"chat": mkRole("chat", "AskUserQuestion")}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: script, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close(ctx) })
	if err := first.RegisterHook(stop); err != nil {
		t.Fatal(err)
	}
	s, err := first.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the round waits for the user after the Stop hook blocked", func() bool {
		qs, _ := st.SessionQuestions(ctx, s.ID, question.StatusOpen)
		cur, _ := st.Session(ctx, s.ID)
		return len(qs) == 1 && cur.Suspended()
	})
	qs, err := st.SessionQuestions(ctx, s.ID, question.StatusOpen)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AnswerUserQuestion(ctx, qs[0].ID, question.Answers{"Which database?": "SQLite"}, "alice"); err != nil {
		t.Fatal(err)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: script, Workspaces: testWorkspaces{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.RegisterHook(stop); err != nil {
		t.Fatal(err)
	}
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e := &env{h: second, st: st}
	if done := e.waitRoundsDone(t, s.ID, 1); done.EndReason != "natural" {
		t.Fatalf("the round ends after the resumed attempt: %+v", done)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(active, []bool{false, true}) {
		t.Fatalf("stop_hook_active per attempt: %v, want [false true]", active)
	}
}
