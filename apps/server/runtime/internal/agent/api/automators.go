package api

import (
	"cmp"
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// ---- 全局与工作空间的团队 ----

// listCatalogTeams 返回全局可用团队目录.
func (h *Handler) listCatalogTeams(w http.ResponseWriter, r *http.Request) {
	list := h.Engine.Catalog(r.Context())
	for i, t := range list {
		if t.Template == "" {
			h.localize(t.AutomatorID, contrib.RequestLocale(r), &list[i].Name, &list[i].Description)
		}
	}
	httpx.OK(w, list)
}

// listWorkspaceTeams 返回工作空间内全部团队 (支持 q, limit, automator 与 ids 筛选).
func (h *Handler) listWorkspaceTeams(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := httpx.Query(r)
	f, ids, automatorID := parseOptionFilter(q), q.IDs("ids"), q.Get("automator")
	if q.Fail(w) {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), id); !found {
		return
	}
	list, err := h.Engine.Teams(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	for i, t := range list {
		if t.Template == "" {
			h.localize(t.AutomatorID, contrib.RequestLocale(r), &list[i].Name, &list[i].Description)
		}
	}
	list = slices.DeleteFunc(list, func(t automator.TeamView) bool {
		return (automatorID != "" && t.AutomatorID != automatorID) || (len(ids) > 0 && !slices.Contains(ids, t.ID))
	})
	if list == nil {
		list = []automator.TeamView{}
	}
	httpx.OK(w, filterOptions(list, f, func(t automator.TeamView) []string { return []string{t.Name, t.Key} }))
}

// updateWorkspaceTeam 全量替换团队各 Role 的模型与推理预设 (校验模型存在性, 仅作用于后续新建的顶层会话).
func (h *Handler) updateWorkspaceTeam(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	teamID, valid := httpx.PathID(w, r, "teamID")
	if !valid {
		return
	}
	var in struct {
		RoleOverrides map[string]automator.RoleOverride `json:"role_overrides"`
	}
	if !httpx.DecodeStrict(w, r, &in) {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), id); !found {
		return
	}
	for _, o := range in.RoleOverrides {
		if model := strings.TrimSpace(o.Model); model != "" {
			if err := h.Harness.CheckModel(r.Context(), model); err != nil {
				apiErrors.Fail(w, err)
				return
			}
		}
	}
	team, err := h.Engine.SetRoleOverrides(r.Context(), id, teamID, in.RoleOverrides)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	if team.Template == "" {
		h.localize(team.AutomatorID, contrib.RequestLocale(r), &team.Name, &team.Description)
	}
	httpx.OK(w, team)
}

// ---- 会话的团队归属 ----

// sessionView 附加会话的团队归属, 搜索命中摘录与列表工作空间名称 (非团队会话归属字段为 null).
type sessionView struct {
	*session.Session
	TeamID        *int64               `json:"team_id"`
	TeamName      *string              `json:"team_name"`
	AutomatorID   *string              `json:"automator_id"`
	Label         *string              `json:"label"`
	Pinned        *bool                `json:"pinned"`
	Attention     *string              `json:"attention,omitempty"`
	RetryPlan     *automator.RetryPlan `json:"retry_plan"`
	Match         *sessionMatch        `json:"match,omitempty"`
	WorkspaceName string               `json:"workspace_name,omitempty"`
}

func (h *Handler) sessionViews(ctx context.Context, list []*session.Session) ([]sessionView, error) {
	out := make([]sessionView, len(list))
	roots := make([]int64, 0, len(list))
	for i, s := range list {
		out[i] = sessionView{Session: s}
		roots = append(roots, cmp.Or(s.RootSessionID, s.ID))
	}
	if len(list) == 0 {
		return out, nil
	}
	slices.Sort(roots)
	owners, err := h.Engine.Owners(ctx, slices.Compact(roots))
	if err != nil {
		return nil, err
	}
	for i, s := range list {
		if o, found := owners[cmp.Or(s.RootSessionID, s.ID)]; found {
			teamID, teamName, automatorID, label, pinned := o.TeamID, o.TeamName, o.AutomatorID, o.Label, o.Pinned
			out[i].TeamID, out[i].TeamName, out[i].AutomatorID, out[i].Label, out[i].Pinned = &teamID, &teamName, &automatorID, &label, &pinned
			if cmp.Or(s.RootSessionID, s.ID) == s.ID {
				if o.Attention != "" {
					att := o.Attention
					out[i].Attention = &att
				}
				out[i].RetryPlan = o.RetryPlan
			}
		}
	}
	return out, nil
}

func (h *Handler) sessionViewOf(ctx context.Context, s *session.Session) (sessionView, error) {
	views, err := h.sessionViews(ctx, []*session.Session{s})
	if err != nil {
		return sessionView{}, err
	}
	return views[0], nil
}

func (h *Handler) getSession(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	h.writeSession(w, r.Context(), id)
}

func (h *Handler) writeSession(w http.ResponseWriter, ctx context.Context, id int64) {
	s, err := h.Harness.Session(ctx, id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	v, err := h.sessionViewOf(ctx, s)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, v)
}
