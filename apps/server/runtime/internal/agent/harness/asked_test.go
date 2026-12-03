package harness

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// askedModel: worker 按步数走脚本, helper 一直跑到这一轮被取消, 别的 Role 回一句话.
type askedModel struct {
	fakeTarget
	worker func(step int) loop.Reply
}

func (m askedModel) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	switch {
	case titleRequest(req):
		return loop.Reply{}, errNoTitle
	case roleOf(req) == "helper":
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	case roleOf(req) == "worker":
		return m.worker(stepOf(req)), nil
	}
	return text("ok"), nil
}

// 父会话问的这一轮 (SendMessage 来的输入进了这一轮) 记在这一轮的输入里, 不在内存里: 子会话这一轮挂起时重启, 续跑结束时它还没停
// (派生的 helper 还在跑), 回复照样交回父会话.
func TestAnAskedRoundRepliesToTheParentAfterARestart(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	cat := testCatalog{"boss": mkRole("boss", "SessionSpawn", "AskUserQuestion"), "worker": mkRole("worker", "SessionSpawn(helper)", "AskUserQuestion"), "helper": mkRole("helper")}
	first, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Workspaces: testWorkspaces{}, Model: askedModel{worker: func(step int) loop.Reply {
		if step == 0 {
			return text("started")
		}
		return call("ask", "AskUserQuestion", questionInput)
	}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close(ctx) })
	boss, err := first.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "boss"})
	if err != nil {
		t.Fatal(err)
	}
	worker := &session.Session{WorkspaceID: 1, Role: "worker", ParentSessionID: &boss.ID, Depth: 1}
	if err := st.CreateSession(ctx, worker); err != nil {
		t.Fatal(err)
	}
	ask := func(text string) {
		t.Helper()
		in := &session.Input{SessionID: worker.ID, Kind: session.InputParent, Text: text, Sender: fmt.Sprintf("session:%d", boss.ID)}
		if _, err := st.EnqueueInputActiveWith(ctx, in, nil); err != nil {
			t.Fatal(err)
		}
		first.wake(worker.ID)
	}
	e1 := &env{h: first, st: st}
	ask("start") // 委派
	e1.waitRoundsDone(t, worker.ID, 1)
	ask("how far are you?") // 父会话问
	waitFor(t, "the worker waits for the user", func() bool {
		qs, _ := st.SessionQuestions(ctx, worker.ID, question.StatusOpen)
		cur, _ := first.Session(ctx, worker.ID)
		return len(qs) == 1 && cur.Suspended()
	})
	qs, err := st.SessionQuestions(ctx, worker.ID, question.StatusOpen)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AnswerUserQuestion(ctx, qs[0].ID, question.Answers{"Which database?": "SQLite"}, "alice"); err != nil {
		t.Fatal(err)
	}

	second, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Workspaces: testWorkspaces{}, Model: askedModel{worker: func(step int) loop.Reply {
		if step == 2 {
			return call("spawn", "SessionSpawn", `{"description":"help","prompt":"help","role":"helper"}`)
		}
		return text("worker answer")
	}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close(ctx) })
	if err := second.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	e2 := &env{h: second, st: st}
	done := e2.waitRoundsDone(t, worker.ID, 2)
	if done.EndReason != "natural" || done.Status == session.Stopped {
		t.Fatalf("the asked round ends while the worker still has a running child: %+v", done)
	}
	waitFor(t, "the reply reaches the parent", func() bool { return strings.Contains(e2.historyText(t, boss.ID), "worker answer") })
}
