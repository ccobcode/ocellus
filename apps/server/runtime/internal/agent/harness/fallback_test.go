package harness

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// fallbackModel: 默认模型 1:a 额度不足, 由 2:b 接替; 记下每次 (非起标题) 调用用的模型.
type fallbackModel struct {
	mu   sync.Mutex
	used []string
}

func (m *fallbackModel) Resolve(_ context.Context, ref string) (loop.Profile, error) {
	if ref == "2:b" {
		return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, nil
	}
	return loop.Profile{Provider: 1, Model: "a", Window: 200_000}, nil
}

func (m *fallbackModel) Fallback(_ context.Context, from loop.Profile, cause error, _ int) (loop.Profile, bool) {
	if from.Model != "a" || cause == nil {
		return loop.Profile{}, false
	}
	return loop.Profile{Provider: 2, Model: "b", Window: 200_000}, true
}

func (m *fallbackModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	m.mu.Lock()
	m.used = append(m.used, req.Profile.Model)
	m.mu.Unlock()
	if req.Profile.Model == "a" {
		return loop.Reply{}, &loop.FailedRequest{Err: errors.New("insufficient_quota"), Model: "a", Status: 429, Cause: "billing"}
	}
	return loop.Reply{Stop: loop.StopEnd, Parts: []loop.Part{{Type: "text", Text: "ok"}}}, nil
}

// 模型故障由别的模型接替后, 会话锁定到接替模型: 会话模型改成接替模型的引用, 之后各轮直接用它, 不再回去试原模型;
// 被接替的失败请求照常记下, 关联到接替模型产出的那条回复.
func TestASessionStaysOnTheModelThatTookOver(t *testing.T) {
	db := openDB(t)
	m := &fallbackModel{}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.waitRoundsDone(t, s.ID, 1); got.EndReason != "natural" || got.Model != "2:b" {
		t.Fatalf("接替后正常结束并锁定到 2:b: end=%s model=%q", got.EndReason, got.Model)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	m.mu.Lock()
	used := append([]string(nil), m.used...)
	m.mu.Unlock()
	if len(used) != 3 || used[0] != "a" || used[1] != "b" || used[2] != "b" {
		t.Fatalf("第一轮 a 失败后 b 接替, 第二轮直接 b: %v", used)
	}

	msgs, _ := e.h.History(ctx, s.ID, -1, 100)
	var replies []int
	for _, msg := range msgs {
		var meta loop.MessageMeta
		if msg.Role == "assistant" && json.Unmarshal(msg.Meta, &meta) == nil {
			if meta.Model != "b" || meta.Provider != 2 {
				t.Fatalf("回复记的是接替模型: %+v", meta)
			}
			replies = append(replies, msg.Seq)
		}
	}
	list, err := e.h.FailedRequests(ctx, FailedRequestQuery{SessionID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(replies) != 2 || len(list) != 1 || list[0].Seq != replies[0] || list[0].Cause != "billing" || list[0].Model != "a" {
		t.Fatalf("被接替的失败请求关联到接替后的第一条回复 %v: %+v", replies, list)
	}
}
