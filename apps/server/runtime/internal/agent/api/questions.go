package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
)

func (h *Handler) decider(ctx context.Context) string {
	if h.UserOf != nil {
		if u := strings.TrimSpace(h.UserOf(ctx)); u != "" {
			return u
		}
	}
	return "user"
}

// answerUserQuestion 提交会话提问答复; 缺项返回 400, 会话未等待该提问返回 409.
func (h *Handler) answerUserQuestion(w http.ResponseWriter, r *http.Request) {
	id, good := httpx.PathID(w, r, "questionID")
	if !good {
		return
	}
	var in struct {
		Answers question.Answers `json:"answers"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	q, err := h.Harness.AnswerUserQuestion(r.Context(), id, in.Answers, h.decider(r.Context()))
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, q)
}
