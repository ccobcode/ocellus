package contrib

import (
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 向插件宿主重导出的 Agent 类型与函数门面 (插件宿主仅依赖本包, 由 runtime/internal/arch 的 TestPluginLayering 守卫).

type (
	Role         = role.Role
	Form         = role.Form
	ToolContract = role.ToolContract
	PluginPrompt = role.PluginPrompt
)

const (
	BaseRoleName  = role.BaseName
	ToolMCPPrefix = tool.MCPPrefix
)

var (
	BaseRole       = role.Base
	WithTools      = role.WithTools
	ParseTools     = role.ParseTools
	ParseToolGroup = role.ParseToolGroup
	FormRoles      = role.FormRoles
)

type Skill = skill.Skill

const (
	SkillScopeGlobal  = skill.ScopeGlobal
	SkillScopeProject = skill.ScopeProject
	SkillScopePlugin  = skill.ScopePlugin
)

var (
	LoadSkills = skill.Load
	ScanSkills = skill.Scan
	SkillsAt   = skill.At
)

type (
	ToolEnv      = tool.Env
	ToolDef      = tool.Def
	ToolResult   = tool.Result
	ToolRegistry = tool.Registry
	ToolMedia    = tool.Media
)

var (
	ToolErrorf        = tool.Errorf
	PluginToolName    = tool.PluginName
	CompileToolSchema = loop.CompileInputSchema
)

type (
	Automator        = automator.Automator
	Rule             = automator.Rule
	Trigger          = automator.Trigger
	Action           = automator.Action
	AutomatorEvent   = automator.Event
	AutomatorScope   = automator.Scope
	Owner            = automator.Owner
	UsageWindow      = automator.UsageWindow
	ToolCallsQuery   = automator.ToolCallsQuery
	TeamPort         = automator.TeamPort
	TeamTemplates    = automator.TeamTemplates
	TeamSkills       = automator.TeamSkills
	SelfTeamTemplate = automator.SelfTeamTemplate
)

const KindActionFailed = automator.KindActionFailed

var (
	ValidateAutomatorID = automator.ValidateID
	ValidateRuleName    = automator.ValidateRuleName
	OnHook              = automator.OnHook
	OnDomain            = automator.OnDomain
	Every               = automator.Every
	OnWake              = automator.OnWake
	OnActionFailed      = automator.OnActionFailed
)

type (
	Hook       = hook.Hook
	HookEvent  = hook.Event
	HookInput  = hook.Input
	HookOutput = hook.Output
)
