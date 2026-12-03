package api

import (
	"fmt"
	"net/http"
	"strconv"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

type modelRequestBody struct {
	Body string `json:"body"`
}

// modelRequest 按指定消息 seq 对应的历史与当前配置重建发往供应商的请求体原文 (不实际发送).
func (h *Handler) modelRequest(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	seq, err := strconv.Atoi(r.PathValue("seq"))
	if err != nil || seq < 0 {
		httpx.Fail(w, http.StatusBadRequest, "request.badPath", fmt.Sprintf("invalid seq in the path: %q", r.PathValue("seq")),
			map[string]any{"name": "seq", "value": r.PathValue("seq")})
		return
	}
	req, err := h.Harness.ModelRequest(r.Context(), id, seq)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	body, err := h.Models.RequestBody(r.Context(), req)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, modelRequestBody{Body: string(body)})
}
