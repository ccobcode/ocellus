package agent

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
)

// liveCatalog 通过原子指针包装 contrib.Catalog, 使原地重装配对调用方引用透明.
type liveCatalog struct{ cur atomic.Pointer[catalogBox] }

type catalogBox struct{ contrib.Catalog }

func (l *liveCatalog) set(c contrib.Catalog) { l.cur.Store(&catalogBox{c}) }
func (l *liveCatalog) get() contrib.Catalog  { return l.cur.Load().Catalog }

func (l *liveCatalog) Role(name string) (*role.Role, bool) { return l.get().Role(name) }
func (l *liveCatalog) Roles() []*role.Role                 { return l.get().Roles() }
func (l *liveCatalog) PluginPrompts() []role.PluginPrompt  { return l.get().PluginPrompts() }
func (l *liveCatalog) RoleDisplayName(name, locale string) (string, bool) {
	return l.get().RoleDisplayName(name, locale)
}
func (l *liveCatalog) RoleLayers(ctx context.Context, workspaceID int64, template, r string) ([]contrib.PromptLayer, error) {
	return l.get().RoleLayers(ctx, workspaceID, template, r)
}
func (l *liveCatalog) AutomatorText(id, locale string) (string, string, bool) {
	return l.get().AutomatorText(id, locale)
}
func (l *liveCatalog) Skill(name string) (skill.Skill, bool) { return l.get().Skill(name) }
func (l *liveCatalog) Skills() []skill.Skill                 { return l.get().Skills() }
func (l *liveCatalog) SkillsFor(r *role.Role, workspaceID int64) []skill.Skill {
	return l.get().SkillsFor(r, workspaceID)
}
func (l *liveCatalog) ProjectSkills(workspaceID int64) []skill.Skill {
	return l.get().ProjectSkills(workspaceID)
}
func (l *liveCatalog) Panes() []contrib.Pane           { return l.get().Panes() }
func (l *liveCatalog) Views() []contrib.ViewInfo       { return l.get().Views() }
func (l *liveCatalog) Mentions() []contrib.MentionKind { return l.get().Mentions() }
func (l *liveCatalog) Mention(kind string) (contrib.MentionKind, bool) {
	return l.get().Mention(kind)
}
func (l *liveCatalog) ServeHTTP(w http.ResponseWriter, r *http.Request) { l.get().ServeHTTP(w, r) }
