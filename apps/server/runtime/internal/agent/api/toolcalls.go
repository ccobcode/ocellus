package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

type ToolCallReport struct {
	*harness.ToolCallReport
	From       *time.Time                `json:"from"`
	To         time.Time                 `json:"to"`
	Automators []automator.AutomatorInfo `json:"automators"`
}

// toolCallReport 返回工具与 Skill 调用统计 (支持范围参数与 automator 过滤).
func (h *Handler) toolCallReport(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	sc := scopeOf(q)
	if q.Fail(w) {
		return
	}
	query := harness.ToolCallQuery{From: sc.from, WorkspaceID: sc.workspaceID, SessionID: sc.sessionID, Role: sc.role}
	out := ToolCallReport{From: sc.fromPtr, To: sc.to, Automators: h.Engine.Automators()}
	for i, a := range out.Automators {
		h.localize(a.ID, contrib.RequestLocale(r), &out.Automators[i].Name, &out.Automators[i].Description)
	}
	if automatorID := strings.TrimSpace(q.Get("automator")); automatorID != "" {
		ids, err := h.Engine.AutomatorSessions(r.Context(), automatorID)
		if err != nil {
			apiErrors.Fail(w, err)
			return
		}
		query.RootSessionIDs = ids
	}
	report, err := h.Harness.ToolCallReport(r.Context(), query)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	out.ToolCallReport = report
	httpx.OK(w, out)
}
