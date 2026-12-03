package api

import (
	"context"
	"net/http"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
)

// questionHarness 记下转给 Harness 的回答, 按回答返回结果: "A" 收下, "B" 是会话不在等这一问, 别的不合法.
type questionHarness struct {
	harnessAPI
	by string
}

func (h *questionHarness) AnswerUserQuestion(_ context.Context, id int64, answers question.Answers, by string) (*question.Request, error) {
	h.by = by
	switch answers["Which option?"] {
	case "A":
		return &question.Request{ID: id, Status: question.StatusAnswered, Answers: answers, AnsweredBy: by}, nil
	case "B":
		return nil, question.ErrConflict
	}
	return nil, question.ErrInvalid
}

// 回答会话里的提问经 Harness: 回答人是鉴权上下文里的用户; 不合法 400, 会话不在等这一问 409, 编号不对 400.
func TestAnswerUserQuestionRoute(t *testing.T) {
	h, _ := storeHandler(t)
	fake := &questionHarness{}
	h.Harness = fake
	answer := func(v string) map[string]any { return map[string]any{"answers": map[string]string{"Which option?": v}} }
	code, raw, _ := apiCall(t, h, "POST", "/questions/3/answer", answer("A"))
	if q := dataAs[question.Request](t, raw); code != http.StatusOK || q.ID != 3 || q.Status != question.StatusAnswered || fake.by != "alice" {
		t.Fatalf("answer: %d %s by %q", code, raw, fake.by)
	}
	for path, c := range map[string]struct {
		body any
		want int
	}{
		"/questions/3/answer": {answer("B"), http.StatusConflict},
		"/questions/4/answer": {answer(""), http.StatusBadRequest},
		"/questions/x/answer": {answer("A"), http.StatusBadRequest},
	} {
		if code, _, _ := apiCall(t, h, "POST", path, c.body); code != c.want {
			t.Errorf("%s: %d, want %d", path, code, c.want)
		}
	}
}
