package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 工具调用统计落库于 agent_tool_calls (独立于会话留存), 供控制台聚合调用次数, 结局与耗时并对照当前 Role 配置.

const (
	failuresPerName = 5
	errorHeadRunes  = 200
)

// recordToolCalls 落库工具调用统计 (写库失败仅告警); Skill 调用同时记录当时可见 Skill 的作用领域.
func (h *Harness) recordToolCalls(s *session.Session, calls []loop.CallRecord) {
	rows := make([]store.ToolCall, len(calls))
	var visible map[string]skill.Skill
	for i, c := range calls {
		row := store.ToolCall{
			SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, ToolUseID: c.Call.ID,
			Tool: c.Call.Name, Outcome: string(c.Outcome), OutputSize: len(c.Result.Output),
		}
		if c.Executed {
			row.Ms = &c.Ms
		}
		if c.Outcome != loop.CallOK {
			row.Error = errorHead(c.Result.Output)
		}
		if c.Call.Name == skillToolName {
			var in skillIn
			_ = json.Unmarshal(c.Call.Input, &in)
			if visible == nil {
				visible = map[string]skill.Skill{}
				if r, ok := h.sessionRole(background(), s); ok {
					for _, v := range h.catalog.SkillsFor(r, s.WorkspaceID) {
						visible[v.Name] = v
					}
				}
			}
			row.Skill, row.SkillScope = in.Skill, visible[in.Skill].Scope
		}
		rows[i] = row
	}
	if err := h.st.RecordToolCalls(background(), rows); err != nil {
		slog.Warn("record the tool call", "session", s.ID, "err", err)
	}
}

func errorHead(s string) string {
	return clip.Runes(strings.TrimSpace(s), errorHeadRunes)
}

type ToolCallQuery = store.ToolCallQuery

type CallFailure = store.CallFailure

type CallStats struct {
	Calls       int `json:"calls"`
	Sessions    int `json:"sessions"`
	OK          int `json:"ok"`
	Errors      int `json:"errors"`
	Denied      int `json:"denied"`
	Timeouts    int `json:"timeouts"`
	Interrupted int `json:"interrupted"`
	Unknown     int `json:"unknown"`
	// AvgMs, P95Ms 仅统计实际执行的调用.
	AvgMs    int64         `json:"avg_ms"`
	P95Ms    int64         `json:"p95_ms"`
	LastAt   *time.Time    `json:"last_at"`
	Failures []CallFailure `json:"failures"`
}

type ToolUsage struct {
	Name   string `json:"name"`
	Plugin string `json:"plugin"`
	MCP    bool   `json:"mcp"`
	// Registered 为 false 表示工具当前未在注册表或已连 MCP 服务器中.
	Registered bool     `json:"registered"`
	Roles      []string `json:"roles"`
	// Offered 为范围内提供该工具的 Role 所运行会话总数.
	Offered int `json:"offered"`
	// PromptTokens 为工具定义单次请求的估算 token 数.
	PromptTokens int `json:"prompt_tokens"`
	CallStats
}

// SkillUsage 汇总 Skill 使用情况; 项目级 Skill 按工作空间分列, 其余按名称聚合.
type SkillUsage struct {
	Name string `json:"name"`
	// Scope 为 plugin, global 或 project; WorkspaceID 仅项目级 Skill 非零.
	Scope       string `json:"scope"`
	WorkspaceID int64  `json:"workspace_id,omitempty"`
	Plugin      string `json:"plugin"`
	Registered  bool   `json:"registered"`
	// Roles 为引用该 Skill 的 Role (项目级 Skill 对全部 Role 可见); Offered 为对应生效工作空间内会话数.
	Roles        []string `json:"roles"`
	Offered      int      `json:"offered"`
	PromptTokens int      `json:"prompt_tokens"`
	CallStats
}

type ToolCallReport struct {
	Tools  []ToolUsage  `json:"tools"`
	Skills []SkillUsage `json:"skills"`
}

func tokensOf(bytes int) int { return (bytes + bytesPerToken - 1) / bytesPerToken }

// ToolCallReport 聚合范围内工具与 Skill 调用并对照当前 Role 配置; 无过滤条件 (whole) 时包含全部已注册工具, MCP 工具及全部插件/全局 Skill.
func (h *Harness) ToolCallReport(ctx context.Context, q ToolCallQuery) (*ToolCallReport, error) {
	tools, err := h.st.ToolCallAggregates(ctx, q)
	if err != nil {
		return nil, err
	}
	skills, err := h.st.SkillCallAggregates(ctx, q)
	if err != nil {
		return nil, err
	}
	toolFails, err := h.st.RecentToolFailures(ctx, q, failuresPerName)
	if err != nil {
		return nil, err
	}
	skillFails, err := h.st.RecentSkillFailures(ctx, q, failuresPerName)
	if err != nil {
		return nil, err
	}
	sessions, err := h.st.SessionsByRole(ctx, q)
	if err != nil {
		return nil, err
	}
	whole := q.WorkspaceID == 0 && q.SessionID == 0 && q.Role == "" && q.RootSessionIDs == nil
	workspaceID := q.WorkspaceID
	if workspaceID == 0 && q.SessionID > 0 {
		if s, err := h.st.Session(ctx, q.SessionID); err == nil {
			workspaceID = s.WorkspaceID
		}
	}
	perRole := map[string]int{}
	for r, byWorkspace := range sessions {
		for _, n := range byWorkspace {
			perRole[r] += n
		}
	}
	offered := func(roles []string) int {
		n := 0
		for _, r := range roles {
			n += perRole[r]
		}
		return n
	}

	toolRoles := map[string][]string{}
	toolBytes := map[string]int{}
	for _, r := range h.catalog.Roles() {
		for _, rt := range h.roleTools(r, workspaceID) {
			toolRoles[rt.def.Name] = append(toolRoles[rt.def.Name], r.Name)
			toolBytes[rt.def.Name] = max(toolBytes[rt.def.Name], len(rt.desc)+len(rt.def.Schema))
		}
	}

	report := &ToolCallReport{Tools: []ToolUsage{}, Skills: h.skillUsage(skills, skillFails, sessions, workspaceID, whole)}
	toolAgg := map[string]store.CallAggregate{}
	names := map[string]bool{}
	for _, a := range tools {
		toolAgg[a.Name] = a
		names[a.Name] = true
	}
	for name, roles := range toolRoles {
		if whole || offered(roles) > 0 {
			names[name] = true
		}
	}
	mcp := map[string]tool.Def{}
	if h.mcp != nil {
		for _, d := range h.mcp.Tools() {
			mcp[d.Name] = d
		}
	}
	if whole {
		for _, n := range h.tools.Names() {
			names[n] = true
		}
		for n := range mcp {
			names[n] = true
		}
	}
	failsByTool := map[string][]CallFailure{}
	for _, f := range toolFails {
		failsByTool[f.Name] = append(failsByTool[f.Name], f)
	}
	for name := range names {
		isMCP := strings.HasPrefix(name, tool.MCPPrefix)
		def, registered := h.tools.Get(name)
		if isMCP {
			def, registered = mcp[name]
		}
		plugin, _, isPlugin := strings.Cut(name, "__")
		if !isPlugin || isMCP {
			plugin = ""
		}
		size := toolBytes[name]
		if size == 0 && registered {
			size = len(def.Description) + len(def.Schema)
		}
		report.Tools = append(report.Tools, ToolUsage{
			Name: name, Plugin: plugin, MCP: isMCP, Registered: registered, Roles: orEmpty(toolRoles[name]),
			Offered: offered(toolRoles[name]), PromptTokens: tokensOf(size),
			CallStats: callStats(toolAgg[name], failsByTool[name]),
		})
	}
	slices.SortFunc(report.Tools, func(a, b ToolUsage) int {
		return cmp.Or(b.Calls-a.Calls, b.Offered-a.Offered, strings.Compare(a.Name, b.Name))
	})
	return report, nil
}

// skillRow 为 Skill 统计分组键 (项目级按工作空间区分, 其余 workspace 为 0), 与 store.SkillCallAggregates 对齐.
type skillRow struct {
	name, scope string
	workspace   int64
}

type skillOffer struct {
	skill   skill.Skill
	roles   []string
	offered int
}

// skillUsage 汇总 Skill 统计; 同名项目级 Skill 覆盖全局级且不计入被覆盖工作空间的全局 Offered; whole 时列出全部插件与全局 Skill.
func (h *Harness) skillUsage(aggs []store.CallAggregate, fails []CallFailure, sessions map[string]map[int64]int, workspaceID int64, whole bool) []SkillUsage {
	project := map[int64]map[string]skill.Skill{}
	read := func(ws int64) {
		if _, done := project[ws]; done || ws <= 0 {
			return
		}
		project[ws] = map[string]skill.Skill{}
		for _, s := range h.catalog.ProjectSkills(ws) {
			project[ws][s.Name] = s
		}
	}
	read(workspaceID)
	if workspaceID == 0 {
		for _, byWorkspace := range sessions {
			for ws := range byWorkspace {
				read(ws)
			}
		}
		for _, a := range aggs {
			if a.Scope == skill.ScopeProject {
				read(a.WorkspaceID)
			}
		}
	}
	shadowed := func(name string, ws int64) bool {
		_, ok := project[ws][name]
		return ok
	}

	offers := map[skillRow]*skillOffer{}
	for _, s := range h.catalog.Skills() {
		offers[skillRow{s.Name, s.Scope, 0}] = &skillOffer{skill: s}
	}
	roles := []string{}
	for _, r := range h.catalog.Roles() {
		roles = append(roles, r.Name)
		for _, s := range h.catalog.SkillsFor(r, 0) {
			o := offers[skillRow{s.Name, s.Scope, 0}]
			if o == nil || shadowed(s.Name, workspaceID) {
				continue
			}
			o.roles = append(o.roles, r.Name)
			for ws, n := range sessions[r.Name] {
				if !shadowed(s.Name, ws) {
					o.offered += n
				}
			}
		}
	}
	for ws, skills := range project {
		n := 0
		for _, r := range roles {
			n += sessions[r][ws]
		}
		for name, s := range skills {
			offers[skillRow{name, skill.ScopeProject, ws}] = &skillOffer{skill: s, roles: roles, offered: n}
		}
	}

	called := map[skillRow]store.CallAggregate{}
	for _, a := range aggs {
		called[skillRow{a.Name, a.Scope, a.WorkspaceID}] = a
	}
	failed := map[skillRow][]CallFailure{}
	for _, f := range fails {
		k := skillRow{f.Name, f.Scope, 0}
		if f.Scope == skill.ScopeProject {
			k.workspace = f.WorkspaceID
		}
		failed[k] = append(failed[k], f)
	}
	rows := map[skillRow]bool{}
	for k := range called {
		rows[k] = true
	}
	for k, o := range offers {
		if whole || o.offered > 0 {
			rows[k] = true
		}
	}

	out := make([]SkillUsage, 0, len(rows))
	for k := range rows {
		u := SkillUsage{Name: k.name, Scope: k.scope, WorkspaceID: k.workspace, Roles: []string{}, CallStats: callStats(called[k], failed[k])}
		if k.scope == skill.ScopePlugin {
			u.Plugin, _, _ = strings.Cut(k.name, ":")
		}
		if o := offers[k]; o != nil {
			u.Registered, u.Roles, u.Offered = true, orEmpty(o.roles), o.offered
			u.PromptTokens = tokensOf(len("\n- ") + len(k.name) + len(": ") + len(o.skill.Listing()))
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b SkillUsage) int {
		return cmp.Or(b.Calls-a.Calls, b.Offered-a.Offered, strings.Compare(a.Name, b.Name), strings.Compare(a.Scope, b.Scope),
			cmp.Compare(a.WorkspaceID, b.WorkspaceID))
	})
	return out
}

func callStats(a store.CallAggregate, fails []CallFailure) CallStats {
	st := CallStats{
		Calls: a.Calls, Sessions: a.Sessions, OK: a.OK, Errors: a.Errors, Denied: a.Denied, Timeouts: a.Timeouts,
		Interrupted: a.Interrupted, Unknown: a.Unknown, AvgMs: a.AvgMs, P95Ms: a.P95Ms, Failures: orEmpty(fails),
	}
	if a.Calls > 0 {
		at := a.LastAt
		st.LastAt = &at
	}
	return st
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}
