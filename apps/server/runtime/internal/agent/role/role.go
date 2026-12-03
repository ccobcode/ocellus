// Package role 定义无状态的会话 Role 契约 (提示词, 工具引用, 限额与默认模型), 供顶层与子会话并发复用.
package role

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"time"
)

// PluginPrompt 为插件注入所有会话的公共说明.
type PluginPrompt struct {
	Plugin string
	Text   string
}

// Role 在装配后只读, 由多会话共享.
type Role struct {
	// Name 在插件 Role 中采用 <plugin>:<name> 形式.
	Name        string
	DisplayName string
	// Icon 为插件前端 icons 表键名, 宿主透传给控制台.
	Icon        string
	Description string
	Prompt      string
	// Tools 声明具体工具名, SessionSpawn(a, b) 派生限定或工具组 (ocellus.*, <plugin>.*, mcp.*, mcp.<server>.*).
	Tools []string
	// ToolContracts 仅覆写本角色可见工具的说明与参数 schema, 保留实现, 超时与读写属性.
	ToolContracts []ToolContract
	// Skills 为插件 Skill 完整名列表 (与全局及项目级 Skill 一并展示在清单, 按需加载).
	Skills []string
	// MaxTurns 为单轮最大轮次; 0 使用 harness 默认值, -1 不限.
	MaxTurns int
	// RoundTimeout 为单轮最长时长; 0 使用 harness 默认值.
	RoundTimeout time.Duration
	// Model, Thinking, Effort 为 Role 默认值; 空串跟随全局配置, 会话显式覆盖时以会话为准.
	Model    string
	Thinking string
	Effort   string
	// Form 非空时标记为表单 Role (通过 FormAdd 提交项, FormDone 结束).
	Form *Form
}

// Form 定义表单 Role 的单项 Schema 与去重键; Alone 限制同一工作空间至多一个活动顶层会话.
type Form struct {
	Item     json.RawMessage
	Key      string
	Alone    bool
	Validate func(ctx context.Context, item json.RawMessage) error
}

func FormRoles(roles []*Role) []string {
	var out []string
	for _, r := range roles {
		if r.Form != nil {
			out = append(out, r.Name)
		}
	}
	return out
}

// ToolContract 覆写指定工具向模型暴露的说明与参数 schema, 空字段保留注册表原值.
type ToolContract struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
}

// WithTools 返回追加工具后的 Role 浅拷贝, 保持原 r 只读不变.
func WithTools(r *Role, tools ...string) *Role {
	out := *r
	out.Tools = append(append([]string(nil), r.Tools...), tools...)
	return &out
}

type Refs struct {
	Tools []string
	Spawn bool
	// Spawnable 为 SessionSpawn(...) 限定的可派生 Role; nil 表示不限.
	Spawnable []string
}

func (r Refs) CanSpawn(roleName string) bool {
	if !r.Spawn {
		return false
	}
	return r.Spawnable == nil || slices.Contains(r.Spawnable, roleName)
}

const (
	OcellusGroup = "ocellus.*"
	MCPGroup     = "mcp.*"
)

type ToolGroupKind string

const (
	ToolGroupNone    ToolGroupKind = ""
	ToolGroupOcellus ToolGroupKind = "ocellus"
	ToolGroupPlugin  ToolGroupKind = "plugin"
	ToolGroupMCP     ToolGroupKind = "mcp"
)

var (
	pluginGroupRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	mcpServerRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

// OcellusTools 为 ocellus.* 展开的宿主内置工具顺序清单.
var OcellusTools = []string{
	"Read", "Glob", "Grep", "Write", "Edit",
	"Bash", "Monitor", "TaskStop", "WebFetch",
	"StepCreate", "StepUpdate", "StepList", "StepGet",
	"SessionSpawn", "SendMessage", "SessionList", "SessionTrace",
	"ScheduleWakeup", "CronCreate", "CronList", "CronDelete",
	"AskUserQuestion",
}

// ParseToolGroup 解析 <group>.* 形式的工具组引用 (ocellus.*, mcp.*, mcp.<server>.*, <plugin>.*).
func ParseToolGroup(ref string) (kind ToolGroupKind, target string, ok bool) {
	base, found := strings.CutSuffix(ref, ".*")
	if !found || base == "" {
		return ToolGroupNone, "", false
	}
	if base == "ocellus" {
		return ToolGroupOcellus, "", true
	}
	if base == "mcp" {
		return ToolGroupMCP, "", true
	}
	if server, isMCP := strings.CutPrefix(base, "mcp."); isMCP {
		if mcpServerRE.MatchString(server) {
			return ToolGroupMCP, server, true
		}
		return ToolGroupNone, "", false
	}
	if pluginGroupRE.MatchString(base) {
		return ToolGroupPlugin, base, true
	}
	return ToolGroupNone, "", false
}

func ParseTools(refs []string) Refs {
	var out Refs
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		name, args, hasArgs := strings.Cut(ref, "(")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out.Tools = append(out.Tools, name)
		if name == OcellusGroup {
			out.Spawn = true
			continue
		}
		if name != "SessionSpawn" {
			continue
		}
		out.Spawn = true
		if !hasArgs {
			continue
		}
		var list []string
		for _, a := range strings.Split(strings.TrimSuffix(strings.TrimSpace(args), ")"), ",") {
			if a = strings.TrimSpace(a); a != "" {
				list = append(list, a)
			}
		}
		if len(list) > 0 {
			out.Spawnable = append(out.Spawnable, list...)
		}
	}
	return out
}

const BaseName = "agent"

// Base 为内置 BaseRole (显示名取运行设置 assistant.name), 装配时由插件宿主追加只读与 base 工具, 运行时由 agentScope 追加工作空间工具.
var Base = &Role{
	Name:        BaseName,
	Description: "Research and coding assistant: reads and writes files in the workspace, runs commands, plans steps, and can hand independent subtasks to child sessions.",
	Tools:       []string{OcellusGroup, MCPGroup},
}
