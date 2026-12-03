package api

import (
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// listBugReports 分页返回待处理或已归档的 bug 报告 (按时间倒序, limit 默认 200 上限 500).
func (h *Handler) listBugReports(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	limit, offset := q.Page(200, 500)
	archived := q.Bool("archived")
	if q.Fail(w) {
		return
	}
	items, err := h.Harness.BugReports(r.Context(), harness.BugReportQuery{Archived: archived, Limit: limit, Offset: offset})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	open, closed, err := h.Harness.CountBugReports(r.Context())
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	total := open
	if archived {
		total = closed
	}
	httpx.OK(w, httpx.Page[harness.BugReport]{Items: items, Total: total})
}

func (h *Handler) countBugReports(w http.ResponseWriter, r *http.Request) {
	open, archived, err := h.Harness.CountBugReports(r.Context())
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]int{"open": open, "archived": archived})
}

func (h *Handler) patchBugReport(w http.ResponseWriter, r *http.Request) {
	id, good := httpx.PathID(w, r, "id")
	if !good {
		return
	}
	var in struct {
		Archived *bool `json:"archived"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if in.Archived == nil {
		httpx.Required(w, "archived")
		return
	}
	if err := h.Harness.ArchiveBugReport(r.Context(), id, *in.Archived); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]any{"id": id, "archived": *in.Archived})
}

func (h *Handler) deleteBugReport(w http.ResponseWriter, r *http.Request) {
	id, good := httpx.PathID(w, r, "id")
	if !good {
		return
	}
	if err := h.Harness.DeleteBugReport(r.Context(), id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]int64{"id": id})
}

// reportBug 记录用户在会话中的问题反馈 (独立于对话流); 同会话同标题已存在时返回原记录 (created=false).
func (h *Handler) reportBug(w http.ResponseWriter, r *http.Request) {
	id, good := httpx.PathID(w, r, "id")
	if !good {
		return
	}
	var in struct {
		Category     string `json:"category"`
		Title        string `json:"title"`
		WhatHappened string `json:"what_happened"`
		Repro        string `json:"repro"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	b, created, err := h.Harness.ReportBug(r.Context(), id, harness.UserBugReport{
		Category: in.Category, Title: in.Title, WhatHappened: in.WhatHappened, Repro: in.Repro,
	})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	httpx.Status(w, status, map[string]any{"report": b, "created": created})
}
