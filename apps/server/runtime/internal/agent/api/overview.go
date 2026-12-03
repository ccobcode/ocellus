package api

import (
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// ---- 首页概况 ----

// OverviewCounts 为首页概况读数: 工作空间总数, 含 running/idle 会话的运行中工作空间 (RunningIDs 升序) 及失败顶层会话数.
type OverviewCounts struct {
	Workspaces     int
	Running        int
	RunningIDs     []int64
	FailedSessions int
}

type overview struct {
	Workspace overviewWorkspace `json:"workspace"`
	Session   overviewSession   `json:"session"`
}

type overviewWorkspace struct {
	Total      int     `json:"total"`
	Running    int     `json:"running"`
	RunningIDs []int64 `json:"running_ids"`
	Experts    int     `json:"experts"`
}

type overviewSession struct {
	Failed int `json:"failed"`
}

func (h *Handler) getOverview(w http.ResponseWriter, r *http.Request) {
	c, err := h.Overview(r.Context())
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	out := overview{
		Workspace: overviewWorkspace{Total: c.Workspaces, Running: c.Running, RunningIDs: c.RunningIDs,
			Experts: h.experts()},
		Session: overviewSession{Failed: c.FailedSessions},
	}
	if out.Workspace.RunningIDs == nil {
		out.Workspace.RunningIDs = []int64{}
	}
	httpx.OK(w, out)
}

// experts 统计 Role 目录中除内置助手 (BaseRoleName) 以外的专家 Role 数量.
func (h *Handler) experts() int {
	n := 0
	for _, r := range h.Catalog.Roles() {
		if r.Name != contrib.BaseRoleName {
			n++
		}
	}
	return n
}
