package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// messagesFrom 收订阅里 n 条消息反馈 (按到达的先后), 等不到就失败.
func messagesFrom(t *testing.T, feed <-chan Feedback, n int) []*session.Message {
	t.Helper()
	var out []*session.Message
	deadline := time.After(10 * time.Second)
	for len(out) < n {
		select {
		case fb, ok := <-feed:
			if !ok {
				t.Fatalf("订阅断了, 只收到 %d 条", len(out))
			}
			if fb.Kind == "message" {
				out = append(out, fb.Message)
			}
		case <-deadline:
			t.Fatalf("只收到 %d 条消息, 想要 %d", len(out), n)
		}
	}
	return out
}

// 一个事务里写下的消息提交之后按 seq 广播: 结束挂起的一轮时补写的工具结果 (seq N) 在错误消息 (N+1) 之前到, 订阅方按 seq 去重不会丢掉哪一条.
func TestMessagesOfOneTransactionAreBroadcastInSeqOrder(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"t1","name":"SessionSpawn","input":{}}]`)})
	batch := []loop.BatchCall{{Call: loop.ToolCall{ID: "t1", Name: "SessionSpawn"}, Decision: loop.DecisionAllow, Waiting: &loop.Wait{Kind: waitSessions, IDs: []int64{999}}}}
	raw, _ := json.Marshal(batch)
	putInRound(t, db, s.ID, 1, 0, session.PhaseSuspended, `batch=$4, deadline_at=now() + interval '1 hour'`, raw)
	feed, err := e.h.Subscribe(ctx, s.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	u := &unit{h: e.h, id: s.ID}
	if !u.endDirect(mustSession(t, e, s.ID), batch, loop.EndAPIError, errors.New("model is gone")) {
		t.Fatal("这一轮应结束")
	}
	got := messagesFrom(t, feed, 2)
	if got[0].Seq != 2 || got[1].Seq != 3 || got[1].Kind != kindError || got[0].Round != 1 || got[1].Round != 1 {
		t.Fatalf("先工具结果后错误消息, 都在这一轮: %+v %+v", got[0], got[1])
	}
}

// 补齐悬空的调用时并进已有工具结果消息的 "已中断" 也广播: 订阅方已经收到过这条消息 (同一个 seq), 照常再收到一次追加之后的.
func TestBackfilledInterruptedResultsAreBroadcast(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"a","name":"Read","input":{}},{"type":"tool_call","tool_use_id":"b","name":"Read","input":{}}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 2, Role: "user", Parts: json.RawMessage(`[{"type":"tool_result","tool_use_id":"a","output":"A"}]`)})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	feed, err := e.h.Subscribe(ctx, s.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	if got := messagesFrom(t, feed, 3); got[2].Seq != 2 {
		t.Fatalf("先回放历史: %+v", got)
	}
	e.h.terminateLeaf(ctx, mustSession(t, e, s.ID), EndRestart)
	got := messagesFrom(t, feed, 1)[0]
	var parts []loop.Part
	_ = json.Unmarshal(got.Parts, &parts)
	if got.Seq != 2 || len(parts) != 2 || parts[1].ToolUseID != "b" {
		t.Fatalf("追加了 b 的已中断结果的那条消息再广播一次: %+v", got)
	}
	if cur := mustSession(t, e, s.ID); cur.EndReason != string(EndRestart) {
		t.Fatalf("这一轮按重启结束: %+v", cur)
	}
}

// framesUntilQuiet 收订阅里的帧, 直到 quiet 这么久没有新的.
func framesUntilQuiet(feed <-chan Feedback, quiet time.Duration) []Feedback {
	var out []Feedback
	for {
		select {
		case fb, ok := <-feed:
			if !ok {
				return out
			}
			out = append(out, fb)
		case <-time.After(quiet):
			return out
		}
	}
}

// 一次提交的帧在提交之后才发: 写下的消息按 seq (原地追加的那条以原来的 seq 再来一次), 之后是改了的方面, 会话行最后;
// 同一个事务里会话行改了几次也只发一帧.
func TestFramesOfACommitArriveAfterItInSeqOrderOnce(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 0, Role: "user", Kind: "input", Parts: json.RawMessage(`[{"type":"text","text":"go"}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 1, Role: "assistant", Parts: json.RawMessage(`[{"type":"tool_call","tool_use_id":"a","name":"Read","input":{}},{"type":"tool_call","tool_use_id":"b","name":"Read","input":{}}]`)})
	_ = e.st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 2, Role: "user", Parts: json.RawMessage(`[{"type":"tool_result","tool_use_id":"a","output":"A"}]`)})
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, `deadline_at=now() + interval '1 hour'`)
	feed, err := e.h.Subscribe(ctx, s.ID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if snap := framesUntilQuiet(feed, 300*time.Millisecond); len(snap) == 0 || snap[len(snap)-1].Kind != "session" || snap[len(snap)-1].Session.Phase != session.PhaseRunning {
		t.Fatalf("订阅先给快照, 会话行在最后: %+v", snap)
	}
	err = e.st.InTx(ctx, func(tx *store.Tx) error {
		if err := tx.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: 3, Role: "assistant", Parts: json.RawMessage(`[{"type":"text","text":"done"}]`)}); err != nil {
			return err
		}
		if _, err := tx.AppendParts(ctx, s.ID, 2, json.RawMessage(`[{"type":"tool_result","tool_use_id":"b","output":"B"}]`)); err != nil {
			return err
		}
		if err := tx.SetBatch(ctx, s.ID, json.RawMessage(`[]`)); err != nil {
			return err
		}
		if err := tx.ClearBatch(ctx, s.ID); err != nil {
			return err
		}
		if early := framesUntilQuiet(feed, 200*time.Millisecond); len(early) > 0 {
			t.Errorf("提交之前不该有帧: %+v", early)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := framesUntilQuiet(feed, 500*time.Millisecond)
	var kinds []string
	for _, fb := range got {
		k := fb.Kind
		if fb.Message != nil {
			k = fmt.Sprintf("message %d", fb.Message.Seq)
		}
		kinds = append(kinds, k)
	}
	if strings.Join(kinds, ", ") != "message 2, message 3, session" {
		t.Fatalf("消息按 seq, 会话行一帧: %v", kinds)
	}
	if last := got[len(got)-1].Session; last == nil || last.Phase != session.PhaseRunning || last.Batch != nil {
		t.Fatalf("会话行是提交之后的样子: %+v", last)
	}
}

// 工作空间流只给这个工作空间里的会话行: 别的工作空间的会话跑完一轮什么也不给, 这里的会话开跑与停下各有会话行的帧.
func TestTheWorkspaceStreamCarriesOnlyItsOwnSessions(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("chat"))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	feed, err := e.h.SubscribeWorkspace(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 2, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, other.ID, 1)
	if got := framesUntilQuiet(feed, 300*time.Millisecond); len(got) > 0 {
		t.Fatalf("别的工作空间的会话不进这个工作空间的流: %+v", got)
	}
	mine, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, mine.ID, 1)
	var statuses []session.Status
	for _, fb := range framesUntilQuiet(feed, 500*time.Millisecond) {
		if fb.Kind != "session" || fb.SessionID != mine.ID || fb.Session == nil || fb.Session.WorkspaceID != 1 {
			t.Fatalf("只有这个工作空间里的会话行: %+v", fb)
		}
		statuses = append(statuses, fb.Session.Status)
	}
	if len(statuses) < 2 || !slices.Contains(statuses, session.Running) || statuses[len(statuses)-1] != session.Stopped {
		t.Fatalf("开跑与停下都有会话行的帧, 最后是已停止: %v", statuses)
	}
}

// 提交之后的发布按会话加锁: 一个会话的发布 (读快照) 卡住时, 别的会话的帧照常发出.
func TestOneSessionsPublishingDoesNotHoldUpAnother(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	a, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	b, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat"})
	feed, err := e.h.Subscribe(ctx, a.ID, -1)
	if err != nil {
		t.Fatal(err)
	}
	unlock, _ := e.h.pubLocks.lock(ctx, b.ID) // b 的发布正卡在读快照上
	defer unlock()
	if err := e.h.SetArchived(ctx, a.ID, true); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case fb := <-feed:
			if fb.Kind == "session" && fb.Session != nil && fb.Session.ArchivedAt != nil {
				return
			}
		case <-deadline:
			t.Fatal("a's row frame waits for b's publishing")
		}
	}
}
