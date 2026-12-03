package api

import (
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// listFailedRequests 分页返回失败模型请求摘要 (按时间倒序, 不含报文原文).
func (h *Handler) listFailedRequests(w http.ResponseWriter, r *http.Request) {
	params := httpx.Query(r)
	sc := scopeOf(params)
	limit, offset := params.Page(200, 500)
	if params.Fail(w) {
		return
	}
	q := harness.FailedRequestQuery{
		From: sc.from, WorkspaceID: sc.workspaceID, SessionID: sc.sessionID, Role: sc.role, Limit: limit, Offset: offset,
	}
	items, err := h.Harness.FailedRequests(r.Context(), q)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	total, err := h.Harness.CountFailedRequests(r.Context(), q)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, httpx.Page[harness.FailedRequest]{Items: items, Total: total})
}

// getFailedRequest 返回单条失败请求详情; 仅开发者模式包含 RequestBody 原文.
func (h *Handler) getFailedRequest(w http.ResponseWriter, r *http.Request) {
	id, good := httpx.PathID(w, r, "id")
	if !good {
		return
	}
	out, err := h.Harness.FailedRequest(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	if !h.Developer {
		out.RequestBody = ""
	}
	httpx.OK(w, out)
}
