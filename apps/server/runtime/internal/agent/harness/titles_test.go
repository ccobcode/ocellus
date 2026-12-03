package harness

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 标题走会话自己的模型, 一次单轮调用, 用量记成 title.
func TestTitlesFollowLaterRoundsAndKeepManualNames(t *testing.T) {
	var calls atomic.Int32
	db := openDB(t)
	e, _ := newEnvFull(t, db, &titleWriter{ModelPort: okModel("done"), fn: func(_ context.Context, req loop.Request) (loop.Reply, error) {
		calls.Add(1)
		// 测试模型的画像关不掉思考: 不压输出上限 (思考会吃光这份预算)
		if len(req.Tools) != 0 || req.MaxOutput != 0 || req.Thinking != "disabled" {
			t.Errorf("title request must be tool-free with thinking off: %+v", req)
		}
		reply := text("First topic")
		if strings.Contains(req.Messages[0].Parts[0].Text, "second topic") {
			reply = text("Second topic")
		}
		reply.Usage = loop.Usage{Input: 50, Output: 3}
		return reply, nil
	}}, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "first topic"})
	if err != nil {
		t.Fatal(err)
	}
	waitTitle := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			got, err := e.st.Session(ctx, s.ID)
			if err == nil && got.Title == want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("title never became %q", want)
	}
	e.waitRoundsDone(t, s.ID, 1)
	waitTitle("First topic")
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "second topic"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	waitTitle("Second topic")
	if err := e.h.Rename(ctx, s.ID, "My own title"); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "third topic"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 3)
	if err := e.h.generateTitle(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	waitTitle("My own title")
	if calls.Load() != 2 {
		t.Fatalf("manual title made another model request: %d", calls.Load())
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_usage WHERE session_id=$1 AND kind='title' AND role='chat' AND workspace_id=1 AND input=50`, s.ID); n != 2 {
		t.Fatalf("title usage rows: %d", n)
	}
}

func TestClosingTheHarnessCancelsTitleGeneration(t *testing.T) {
	started := make(chan struct{})
	e, _ := newEnvFull(t, openDB(t), &titleWriter{ModelPort: &scriptModel{}, fn: func(ctx context.Context, _ loop.Request) (loop.Reply, error) {
		close(started)
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}, Config{}, nil, mkRole("chat"))
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	// 不跑一轮, 直接往历史里写一条消息, 命名才有内容可总结.
	if err := e.st.AppendMessage(context.Background(), &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Parts: json.RawMessage(`[{"type":"text","text":"Topic"}]`)}); err != nil {
		t.Fatal(err)
	}
	e.h.refreshTitle(s.ID)
	waitCh(t, started)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.h.Close(ctx); err != nil {
		t.Fatal(err)
	}
}
