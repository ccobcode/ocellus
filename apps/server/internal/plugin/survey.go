package plugin

import (
	"context"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/survey"
)

type surveyListIn struct {
	Query  string `json:"query,omitempty" jsonschema:"Keywords on the surveyed host (IP or domain), remark, or error; space-separated, a record matching any keyword is listed, more matches first"`
	Status string `json:"status,omitempty" jsonschema:"Filter by status: queued, running, succeeded or failed"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum surveys to return (default 50, at most 200)"`
	Offset int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type surveyGetIn struct {
	ID string `json:"id" jsonschema:"A survey ID (a number, #<id> or ocellus:survey:<id>) of a survey in this organization"`
}

type surveyCancelIn struct {
	ID string `json:"id" jsonschema:"A survey ID (a number, #<id> or ocellus:survey:<id>) of a survey in this organization"`
}

func (p *Plugin) surveyListTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "List the current organization's surveys, newest first: each with its host, status (queued, running, succeeded, failed), task counts and a summary of what it found. To start a survey, register the target with ocellus__host_register.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in surveyListIn) rt.ToolResult {
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		page, err := p.deps.Surveys.List(ctx, survey.Filter{
			OrganizationID: orgID,
			Query:          in.Query,
			Status:         in.Status,
			Limit:          min(limit, 200),
			Offset:         in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"items": page.Items, "total": page.Total})
	})
}

func (p *Plugin) surveyGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get a survey of the current organization: the job (host, status, task counts, summary, error) and its node tasks (kind, status, attempts, progress and error).",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in surveyGetIn) rt.ToolResult {
		id, err := parseRef(in.ID, "survey")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		s, err := p.deps.Surveys.Get(ctx, id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		if s.OrganizationID != orgID {
			return rt.ErrorResult("survey %d is not in this organization", id)
		}
		tasks, err := p.deps.Surveys.Tasks(ctx, id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		views := make([]map[string]any, len(tasks))
		for i, t := range tasks {
			views[i] = aiSurveyTask(t)
		}
		return jsonResult(map[string]any{"survey": s, "tasks": views})
	})
}

func (p *Plugin) surveyCancelTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Stop a queued or running survey of the current organization: it is marked failed and its node tasks end. The hosts and assets it already found stay. A survey that already finished is returned unchanged.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in surveyCancelIn) rt.ToolResult {
		id, err := parseRef(in.ID, "survey")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		s, err := p.deps.Surveys.Get(ctx, id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		if s.OrganizationID != orgID {
			return rt.ErrorResult("survey %d is not in this organization", id)
		}
		out, err := p.deps.Surveys.Cancel(ctx, p.actor(ctx, env), id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"survey": out})
	})
}

// aiSurveyTask 裁剪节点任务的路由与租约等基础设施字段, 仅保留状态与进度.
func aiSurveyTask(t survey.Task) map[string]any {
	view := map[string]any{
		"id":       t.ID,
		"kind":     t.Kind,
		"status":   t.Status,
		"attempts": t.Attempts,
	}
	if len(t.Progress) > 0 {
		view["progress"] = t.Progress
	}
	if t.Error != "" {
		view["error"] = t.Error
	}
	if t.StartedAt != nil {
		view["started_at"] = t.StartedAt
	}
	if t.FinishedAt != nil {
		view["finished_at"] = t.FinishedAt
	}
	return view
}
