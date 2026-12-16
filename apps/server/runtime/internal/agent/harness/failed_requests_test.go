package harness

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 一轮因 API 错误结束, 而错误上带着失败请求的现场: 记一行, 关联到历史里那条错误消息; 错误上没有现场的 (没发出请求之类) 不记.
func TestAFailedModelRequestIsRecordedAgainstTheErrorMessage(t *testing.T) {
	db := openDB(t)
	var round atomic.Int32
	m := &scriptModel{handler: func(_ string, _ loop.Request, _ int) (loop.Reply, error) {
		if round.Add(1) == 1 {
			return loop.Reply{}, &loop.FailedRequest{
				Err: errors.New("upstream rejected"), Format: "anthropic", Provider: 3, Model: "m", URL: "https://api.example.com/v1/messages",
				Status: 400, RequestID: "req_9", Cause: "invalid_request",
				Attempts:    []loop.Attempt{{At: time.Now(), Ms: 5, Status: 400, Error: "upstream rejected"}},
				RequestBody: []byte(`{"messages":[{"role":"user"}]}`), MessagesOmitted: 4,
				ResponseBody: []byte(`{"error":{"type":"invalid_request_error"}}`), ResponseSize: 42,
			}
		}
		return loop.Reply{}, errors.New("no request was sent")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "api_error" {
		t.Fatalf("按 api_error 结束: %+v", got)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)

	list, err := e.h.FailedRequests(ctx, FailedRequestQuery{SessionID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("只记带现场的那一次: %+v", list)
	}
	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	var errSeq []int
	for _, msg := range msgs {
		if msg.Kind == kindError {
			errSeq = append(errSeq, msg.Seq)
		}
	}
	got := list[0]
	if len(errSeq) != 2 || got.Seq != errSeq[0] || got.Kind != "turn" || got.Role != "chat" || got.WorkspaceID != 1 || got.RootSessionID != s.ID ||
		got.ProviderID != 3 || got.Model != "m" || got.HTTPStatus != 400 || got.Cause != "invalid_request" || got.Error != "upstream rejected" {
		t.Fatalf("关联到第一条错误消息 %v, 种类与归属: %+v", errSeq, got)
	}
	full, err := e.h.FailedRequest(ctx, got.ID)
	if err != nil {
		t.Fatal(err)
	}
	if full.RequestBody != `{"messages":[{"role":"user"}]}` || full.MessagesOmitted != 4 || full.ResponseSize != 42 || full.RequestID != "req_9" {
		t.Fatalf("原文: %+v", full)
	}
}
