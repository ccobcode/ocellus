// Package contrib 定义 Agent 接收插件贡献的接口与类型 (见 @docs/architecture.md), 使 Agent 独立于插件宿主.
package contrib

import (
	"context"
	"io/fs"
	"net/http"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// Catalog 提供插件贡献的 Role, Skill, 分区, 视图, 引用种类, 提示词分层及插件 HTTP 路由.
type Catalog interface {
	Role(name string) (*role.Role, bool)
	// Roles 返回按名排序的全部 Role.
	Roles() []*role.Role
	// PluginPrompts 返回按装配顺序排列的插件公共说明.
	PluginPrompts() []role.PluginPrompt
	RoleDisplayName(name, locale string) (string, bool)
	// RoleLayers 返回指定工作空间与可选模板下, 插件为 Role 提供的系统提示分层.
	RoleLayers(ctx context.Context, workspaceID int64, template, role string) ([]PromptLayer, error)
	AutomatorText(id, locale string) (name, description string, ok bool)
	Skill(name string) (skill.Skill, bool)
	// Skills 返回插件与全局级 Skill (不含工作空间项目级).
	Skills() []skill.Skill
	// SkillsFor 返回 Role 在指定工作空间可见的 Skill; workspaceID 为 0 时仅含插件与全局级.
	SkillsFor(r *role.Role, workspaceID int64) []skill.Skill
	ProjectSkills(workspaceID int64) []skill.Skill
	Panes() []Pane
	Views() []ViewInfo
	Mentions() []MentionKind
	Mention(kind string) (MentionKind, bool)
	// ServeHTTP 伺服插件自定义路由 (/plugins/<id>/...).
	http.Handler
}

// Services 为 Agent 向插件宿主提供的服务集合.
type Services struct {
	Host Host
	// ExternalSkills 为全局外部 Skill 根目录 (skills/<name>/SKILL.md).
	ExternalSkills fs.FS
	// ProjectSkills 返回指定工作空间的目录 (项目级 Skill 位于 skills/<name>/SKILL.md).
	ProjectSkills func(workspaceID int64) fs.FS
}

// Host 为 Agent 向插件暴露的宿主能力端口; 读取范围由调用方传入的 workspaceID 与 automatorID 限定.
type Host interface {
	Scope(workspaceID, teamID int64, automatorID string) (*automator.Scope, error)
	WorkspaceExists(ctx context.Context, workspaceID int64) (bool, error)
	// Owner 返回会话所属团队与顶层会话标签; 无归属时返回 nil.
	Owner(ctx context.Context, sessionID int64) (*automator.Owner, error)
	Wake(ctx context.Context, automatorID string, workspaceID, teamID int64) error
	CreateArtifact(ctx context.Context, a *Artifact) error
	DataChanged(pluginID string, workspaceID int64)
}

// Source 由插件宿主实现, 向已有内置工具的注册表追加插件工具并返回目录与 Automator; 重装配失败时保持现状.
type Source interface {
	Assemble(services Services, tools *tool.Registry) (Catalog, []automator.Automator, error)
}
