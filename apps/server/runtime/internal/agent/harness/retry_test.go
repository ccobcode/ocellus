package harness

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 一轮因为出错没做完, 会话记下最近一次失败: 错误信息 (同历史里的错误消息), 这一轮用的模型 (失败请求的现场里有就取它, 否则按会话的设置解析),
// 时间. 重试是重放: 开一轮新的, 模型拿到的请求和失败那次一样 (重放的标记与错误消息只在历史里给人看),
// 这一轮正常结束后会话不再带着失败. 最近一轮没有失败, 会话正在运行时不能重试 (ErrNotRetryable); 子会话同样能重试.
func TestRetryingAFailedRoundRunsItAgain(t *testing.T) {
	db := openDB(t)
	var failedReq, retried atomic.Pointer[loop.Request]
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		switch {
		case lastIsUserText(req, "核对文档") && failedReq.Load() == nil:
			failedReq.Store(&req)
			return loop.Reply{}, &loop.FailedRequest{Err: errors.New(`POST "https://api.example.com/v1/messages": 404 Not Found`), Model: "gpt-6-luna", Status: 404}
		case lastIsUserText(req, "换个问法"):
			return loop.Reply{}, errors.New("the model refused the request")
		}
		retried.Store(&req)
		return text("做完了"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()

	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "核对文档"})
	if err != nil {
		t.Fatal(err)
	}
	failed := e.waitRoundsDone(t, s.ID, 1)
	if failed.EndReason != "api_error" || failed.ErroredAt == nil || failed.Error != `POST "https://api.example.com/v1/messages": 404 Not Found` ||
		failed.ErrorModel != "gpt-6-luna" || time.Since(*failed.ErroredAt) > time.Minute {
		t.Fatalf("记下最近一次失败: %s %+v", failed.EndReason, failed)
	}
	other, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "换个问法"})
	if err != nil {
		t.Fatal(err)
	}
	if f := e.waitRoundsDone(t, other.ID, 1); f.ErroredAt == nil || f.Error != "the model refused the request" || f.ErrorModel != "fake" {
		t.Fatalf("没有失败请求的现场: 模型按会话的设置解析: %+v", f)
	}

	if err := e.h.Retry(ctx, s.ID, nil); err != nil {
		t.Fatal(err)
	}
	done := e.waitRoundsDone(t, s.ID, 2)
	if done.EndReason != "natural" || done.ErroredAt != nil {
		t.Fatalf("重试的这一轮正常结束, 会话不再带着失败: %s %+v", done.EndReason, done)
	}
	req := retried.Load()
	if req == nil {
		t.Fatal("重试的这一轮没有调模型")
	}
	if !reflect.DeepEqual(req.Messages, failedReq.Load().Messages) || !reflect.DeepEqual(req.System, failedReq.Load().System) {
		t.Fatalf("重放的请求和失败那次一样:\n%+v\n%+v", req.Messages, failedReq.Load().Messages)
	}
	msgs, err := e.h.History(ctx, s.ID, -1, 100)
	if err != nil {
		t.Fatal(err)
	}
	marked := false
	for _, msg := range msgs {
		marked = marked || msg.Kind == kindRetry && strings.Contains(string(msg.Parts), "404 Not Found")
	}
	if !marked {
		t.Fatal("历史里有一条重放的标记, 写着失败的原因")
	}

	if err := e.h.Retry(ctx, s.ID, nil); !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("最近一轮没有失败: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET status='running' WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Retry(ctx, other.ID, nil); !errors.Is(err, ErrNotRetryable) {
		t.Fatalf("会话正在运行: %v", err)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND processed_at IS NULL`, other.ID); n != 0 {
		t.Fatalf("拒绝的重试不入队: %d", n)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET status='stopped' WHERE id=$1`, other.ID); err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &other.ID, Role: "chat"}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	pastRound(t, db, child.ID, 1, 0, -1, "api_error")
	if err := e.h.Retry(ctx, child.ID, nil); err != nil {
		t.Fatalf("子会话失败的一轮同样能重试: %v", err)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND kind=$2`, child.ID, session.InputReplay); n != 1 {
		t.Fatalf("子会话的重试入队: %d", n)
	}
}
