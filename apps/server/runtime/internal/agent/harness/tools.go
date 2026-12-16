package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// sessionEnv 为工具执行提供会话上下文 (tool.Env), 内置工具经类型断言访问 Harness 内部能力.
type sessionEnv struct {
	h *Harness
	s *session.Session
	r *role.Role
	// 本轮解析出的模型引用 (带供应商) 与思考参数 (见 requestSpec), 供派生子会话继承缺省项.
	model, thinking, effort string
	// replaced 表示会话记下的模型已不存在, model 是另选的接替模型 (见 requestSpec).
	replaced bool

	once sync.Once
	ws   tool.Workspace
}

func (e *sessionEnv) SessionID() int64   { return e.s.ID }
func (e *sessionEnv) WorkspaceID() int64 { return e.s.WorkspaceID }
func (e *sessionEnv) OutputLimit() int   { return e.h.cfg().MaxToolOutput }

// LastSeen 优先查询本批已完成的未落库调用, 再查询会话历史.
func (e *sessionEnv) LastSeen(ctx context.Context, path string) (string, bool, error) {
	if sum, ok := loop.SeenEarlier(ctx, path); ok {
		return sum, true, nil
	}
	return e.h.st.LastSeen(ctx, e.s.ID, path)
}

func (e *sessionEnv) PublishOutput(ctx context.Context, output string) {
	if id := loop.ToolUseIDFrom(ctx); id != "" && output != "" {
		e.h.say(Feedback{Kind: "output", SessionID: e.s.ID, ToolUseID: id, Output: output})
	}
}

// Workspace 按需懒打开工作空间目录与沙箱.
func (e *sessionEnv) Workspace() tool.Workspace {
	e.once.Do(func() {
		ws, err := e.h.workspaces.Open(background(), e.s.WorkspaceID)
		if err != nil {
			slog.Warn("open the workspace", "workspace", e.s.WorkspaceID, "err", err)
			ws = noWorkspace{}
		}
		e.ws = ws
	})
	return e.ws
}

type noWorkspace struct{}

func (noWorkspace) Root() *fsx.Root               { return nil }
func (noWorkspace) Ocellus() *fsx.Root            { return nil }
func (noWorkspace) OcellusPath(rel string) string { return "" }
func (noWorkspace) Files() fsx.FS                 { return nil }
func (noWorkspace) Box() *sandbox.Box             { return nil }
func (noWorkspace) Fetch(context.Context, string) (*web.Page, error) {
	return nil, errors.New("the current workspace is not available")
}

// roleTool 为 Role 的绑定工具定义; schema 非空时覆盖 def.Schema (见 role.ToolContract).
type roleTool struct {
	def    tool.Def
	desc   string
	schema json.RawMessage
}

func contractFor(r *role.Role, name string) *role.ToolContract {
	for i := range r.ToolContracts {
		if r.ToolContracts[i].Name == name {
			return &r.ToolContracts[i]
		}
	}
	return nil
}

// roleTools 按 Role 声明顺序展开可用工具与工具组 (ocellus.*, <plugin>.*, mcp.*, mcp.<server>.*, SessionSpawn(...)),
// 并按伴随规则补齐 SendMessage, Monitor, TaskStop, FormAdd/FormDone, Skill 与 BugReportCreate.
func (h *Harness) roleTools(r *role.Role, workspaceID int64) []roleTool {
	refs := role.ParseTools(r.Tools)
	seen := map[string]bool{}
	var out []roleTool
	addDef := func(def tool.Def) {
		if seen[def.Name] {
			return
		}
		seen[def.Name] = true
		desc := def.Description
		var schema json.RawMessage
		if c := contractFor(r, def.Name); c != nil {
			if c.Description != "" {
				desc = c.Description
			}
			if len(c.Schema) > 0 {
				schema = c.Schema
			}
		}
		if def.Name == "SessionSpawn" {
			desc += h.spawnableRoles(refs)
		}
		if def.Name == formAddTool {
			desc += formItemsText(r.Form)
		}
		out = append(out, roleTool{def: def, desc: desc, schema: schema})
	}
	add := func(name string, warnMissing bool) {
		if seen[name] {
			return
		}
		def, ok := h.tools.Get(name)
		if !ok {
			if warnMissing {
				slog.Warn("role names a tool that is not registered", "role", r.Name, "tool", name)
			}
			return
		}
		addDef(def)
	}
	var mcpTools []tool.Def
	if h.mcp != nil {
		mcpTools = h.mcp.Tools()
	}
	for _, n := range refs.Tools {
		if n == "TaskStop" || n == formAddTool || n == formDoneTool {
			continue // TaskStop 随 SessionSpawn/Bash 伴随加入, 表单工具随 Form 伴随加入
		}
		if kind, target, ok := role.ParseToolGroup(n); ok {
			switch kind {
			case role.ToolGroupOcellus:
				for _, bn := range role.OcellusTools {
					if bn == "TaskStop" {
						continue
					}
					add(bn, false)
				}
			case role.ToolGroupPlugin:
				prefix := target + "__"
				for _, pn := range h.tools.Names() {
					if strings.HasPrefix(pn, prefix) {
						add(pn, false)
					}
				}
			case role.ToolGroupMCP:
				prefix := tool.MCPPrefix
				if target != "" {
					prefix = tool.MCPPrefix + target + "__"
				}
				for _, def := range mcpTools {
					if strings.HasPrefix(def.Name, prefix) {
						addDef(def)
					}
				}
			}
			continue
		}
		if strings.HasPrefix(n, tool.MCPPrefix) {
			for _, def := range mcpTools {
				if def.Name == n {
					addDef(def)
					break
				}
			}
			continue
		}
		add(n, true)
	}
	if seen["SessionSpawn"] {
		add("SendMessage", false)
	}
	if seen["Bash"] {
		add("Monitor", false)
	}
	if seen["SessionSpawn"] || seen["Bash"] {
		add("TaskStop", false)
	}
	if r.Form != nil {
		add(formAddTool, false)
		add(formDoneTool, false)
	}
	if len(h.catalog.SkillsFor(r, workspaceID)) > 0 {
		add(skillToolName, false)
	}
	add(bugReportToolName, false) // 所有会话固定提供 BugReportCreate
	return out
}

// sessionTools 计算会话实际可用工具: 顶层会话取 roleTools, 子会话与全部祖先 Role 工具集求交 (含动态 MCP 工具) 以防委派扩权.
// 已失效的祖先 Role 已整体置只读 (见 retireSessions), 求交时跳过.
func (h *Harness) sessionTools(ctx context.Context, s *session.Session, r *role.Role) ([]roleTool, error) {
	tools := h.roleTools(r, s.WorkspaceID)
	if s.ParentSessionID == nil {
		return tools, nil
	}
	ancestors, err := h.st.AncestorRoles(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	for _, name := range ancestors {
		ar, ok := h.catalog.Role(name)
		if !ok {
			continue
		}
		if h.scope != nil {
			ar = h.scope(ctx, &session.Session{ID: s.ID, WorkspaceID: s.WorkspaceID, Role: name}, ar)
		}
		allowed := map[string]bool{}
		for _, rt := range h.roleTools(ar, s.WorkspaceID) {
			allowed[rt.def.Name] = true
		}
		kept := tools[:0]
		for _, rt := range tools {
			if allowed[rt.def.Name] {
				kept = append(kept, rt)
			}
		}
		tools = kept
	}
	// 求交后无 Bash 且无 SessionSpawn 时移除伴随工具 TaskStop.
	canStop := false
	for _, rt := range tools {
		if rt.def.Name == "Bash" || rt.def.Name == "SessionSpawn" {
			canStop = true
			break
		}
	}
	if !canStop {
		kept := tools[:0]
		for _, rt := range tools {
			if rt.def.Name != "TaskStop" {
				kept = append(kept, rt)
			}
		}
		tools = kept
	}
	return tools, nil
}

func (h *Harness) bindTools(env *sessionEnv, tools []roleTool) []loop.Tool {
	var out []loop.Tool
	for _, rt := range tools {
		def := rt.def
		schema := rt.schema
		if len(schema) == 0 {
			schema = def.Schema
		}
		out = append(out, loop.Tool{
			Name: def.Name, Description: rt.desc, Schema: schema,
			Concurrent: def.ReadOnly || def.Concurrent, Timeout: def.Timeout, NoTimeout: def.NoTimeout,
			Call: func(ctx context.Context, in json.RawMessage) loop.ToolResult {
				res := def.Call(ctx, env, in)
				out := loop.ToolResult{Output: res.Output, IsError: res.IsError, Attach: res.Attach, Display: res.Display, EndRound: res.EndRound}
				if len(res.Media) > 0 {
					out.Media = resultMedia(env.Workspace(), res.Media)
				}
				if res.Pending != nil {
					out.Pending = &loop.Wait{Kind: res.Pending.Kind, IDs: res.Pending.IDs}
				}
				if res.Seen != nil {
					out.Seen = &loop.Seen{Path: res.Seen.Path, Sum: res.Seen.Sum}
				}
				return out
			},
		})
	}
	return out
}

func (h *Harness) spawnableRoles(refs role.Refs) string {
	names := refs.Spawnable
	if names == nil {
		return "\n\nRoles you can spawn: any registered Role (set role; default " + role.BaseName + ")."
	}
	slices.Sort(names)
	var b strings.Builder
	b.WriteString("\n\nRoles you can spawn (set role):")
	for _, n := range names {
		if r, ok := h.catalog.Role(n); ok {
			fmt.Fprintf(&b, "\n- %s: %s", n, r.Description)
		}
	}
	return b.String()
}

// RegisterBuiltins 注册全部内置工具 (计划, 会话, 后台 shell/Monitor, 定时, Skill, Bug 报告, 提问与表单); 装配时先于插件校验调用.
func RegisterBuiltins(reg *tool.Registry) error {
	for _, d := range []tool.Def{
		stepCreateDef(), stepUpdateDef(), stepListDef(), stepGetDef(),
		spawnDef(), sendMessageDef(), sessionListDef(), sessionTraceDef(),
		bashDef(), monitorDef(), taskStopDef(),
		scheduleWakeupDef(), cronCreateDef(), cronListDef(), cronDeleteDef(),
		skillDef(), bugReportCreateDef(), askUserQuestionDef(),
		formAddDef(), formDoneDef(),
	} {
		if err := reg.Register(d); err != nil {
			return err
		}
	}
	return nil
}
