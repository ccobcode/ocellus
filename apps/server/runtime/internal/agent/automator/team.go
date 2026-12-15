package automator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// 团队模板相关错误; 声明 Automator.Team 的插件提供模板清单, Skill 目录查询与模板编辑能力,
// 工作空间团队实例由宿主按 (workspace_id, automator_id, template) 物化.
var (
	ErrNoTeam        = errors.New("this Automator has no team templates")
	ErrTeamCall      = errors.New("the plugin could not answer the team call")
	ErrTemplateInUse = errors.New("the team template is still used by workspaces")
)

// templateInUse 拒绝删除仍有工作空间团队在用的模板, 附模板名与工作空间编号供界面提示.
type templateInUse struct {
	template   string
	workspaces []int64
}

func (e *templateInUse) Error() string {
	return fmt.Sprintf("%v: %s (workspaces %s)", ErrTemplateInUse, e.template, e.ids())
}

func (e *templateInUse) Unwrap() error { return ErrTemplateInUse }

func (e *templateInUse) ErrorKey() (string, map[string]any) {
	return "team.templateInUse", map[string]any{"template": e.template, "workspaces": e.ids()}
}

func (e *templateInUse) ids() string {
	ids := make([]string, len(e.workspaces))
	for i, id := range e.workspaces {
		ids[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(ids, ", ")
}

// TeamTemplates 封装 Automator 的职能与模板列表 (保持插件返回顺序).
type TeamTemplates struct {
	Functions []TeamFunction `json:"functions"`
	Templates []TeamTemplate `json:"templates"`
}

// TeamFunction 描述团队职能; Required 为 true 时每个模板至少包含一个对应 Role.
type TeamFunction struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	Hint     string `json:"hint"`
	Required bool   `json:"required,omitempty"`
}

// TeamTemplate 描述团队模板及其 Role; UsedBy 由宿主按 agent_teams 汇总.
type TeamTemplate struct {
	ID          string     `json:"id"`
	Label       string     `json:"label"`
	Description string     `json:"description"`
	Source      string     `json:"source,omitempty"`
	UsedBy      []int64    `json:"used_by,omitempty"`
	Roles       []TeamRole `json:"roles"`
	Skills      []string   `json:"skills"`
}

type TeamRole struct {
	Name        string   `json:"name"`
	Function    string   `json:"function"`
	Description string   `json:"description"`
	Lifecycle   string   `json:"lifecycle"`
	Tools       []string `json:"tools,omitempty"`
	Prompt      string   `json:"prompt,omitempty"`
}

// TeamSkills 描述模板附带的 Skill 目录 (Dir 为绝对路径).
type TeamSkills struct {
	Template string `json:"template"`
	Dir      string `json:"dir"`
}

// TeamPort 是宿主经插件读取与编辑团队模板及 Skill 目录的端口.
type TeamPort struct {
	Templates func(ctx context.Context) (*TeamTemplates, error)
	Skills    func(ctx context.Context, template string) (*TeamSkills, error) // 为 nil 时模板不带 Skill
	Edit      func(ctx context.Context, op string, params map[string]any) (json.RawMessage, error)
}

func (t *TeamTemplates) normalize() {
	if t.Functions == nil {
		t.Functions = []TeamFunction{}
	}
	if t.Templates == nil {
		t.Templates = []TeamTemplate{}
	}
	for i := range t.Templates {
		if t.Templates[i].Roles == nil {
			t.Templates[i].Roles = []TeamRole{}
		}
		if t.Templates[i].Skills == nil {
			t.Templates[i].Skills = []string{}
		}
	}
}

func (t *TeamTemplates) template(id string) (TeamTemplate, bool) {
	i := slices.IndexFunc(t.Templates, func(x TeamTemplate) bool { return x.ID == id })
	if i < 0 {
		return TeamTemplate{}, false
	}
	return t.Templates[i], true
}

func (e *Engine) teamPort(automatorID string) (*TeamPort, error) {
	cfg := e.cfg()
	if _, ok := cfg.infos[automatorID]; !ok {
		return nil, fmt.Errorf("%w: %q", ErrNotFound, automatorID)
	}
	if t := cfg.teams[automatorID]; t != nil {
		return t, nil
	}
	return nil, fmt.Errorf("%w: %s", ErrNoTeam, automatorID)
}

func (e *Engine) localeKey(ctx context.Context) string {
	if e.LocaleOf == nil {
		return ""
	}
	return e.LocaleOf(ctx)
}

func templateCacheKey(automatorID, locale string) string {
	return automatorID + "\x00" + locale
}

func (e *Engine) cachedTemplates(ctx context.Context, automatorID string) *TeamTemplates {
	e.tplMu.RLock()
	defer e.tplMu.RUnlock()
	return e.tplCache[templateCacheKey(automatorID, e.localeKey(ctx))]
}

func (e *Engine) anyCachedTemplates(automatorID string) *TeamTemplates {
	e.tplMu.RLock()
	defer e.tplMu.RUnlock()
	if v := e.tplCache[templateCacheKey(automatorID, "")]; v != nil {
		return v
	}
	prefix := automatorID + "\x00"
	for k, v := range e.tplCache {
		if strings.HasPrefix(k, prefix) {
			return v
		}
	}
	return nil
}

// clone 深拷贝模板目录: 缓存与返回给调用方的副本互不共享切片 (调用方会改写 UsedBy 与 Role 提示词).
func (t *TeamTemplates) clone() *TeamTemplates {
	out := &TeamTemplates{Functions: slices.Clone(t.Functions), Templates: slices.Clone(t.Templates)}
	for i := range out.Templates {
		tpl := &out.Templates[i]
		tpl.UsedBy, tpl.Skills, tpl.Roles = slices.Clone(tpl.UsedBy), slices.Clone(tpl.Skills), slices.Clone(tpl.Roles)
		for j := range tpl.Roles {
			tpl.Roles[j].Tools = slices.Clone(tpl.Roles[j].Tools)
		}
	}
	return out
}

func (e *Engine) setCachedTemplates(ctx context.Context, automatorID string, tpls *TeamTemplates) {
	if tpls == nil {
		return
	}
	copied := tpls.clone()
	e.tplMu.Lock()
	if e.tplCache == nil {
		e.tplCache = map[string]*TeamTemplates{}
	}
	e.tplCache[templateCacheKey(automatorID, e.localeKey(ctx))] = copied
	e.tplMu.Unlock()
}

func (e *Engine) clearCachedTemplates(automatorID string) {
	e.tplMu.Lock()
	if automatorID == "" {
		e.tplCache = nil
	} else {
		prefix := automatorID + "\x00"
		for k := range e.tplCache {
			if strings.HasPrefix(k, prefix) {
				delete(e.tplCache, k)
			}
		}
	}
	e.tplMu.Unlock()
}

// catalogTemplates 优先返回按 (automatorID, locale) 缓存的模板目录, 未命中时向插件拉取.
func (e *Engine) catalogTemplates(ctx context.Context, automatorID string) (*TeamTemplates, error) {
	if cached := e.cachedTemplates(ctx, automatorID); cached != nil {
		return cached, nil
	}
	port, err := e.teamPort(automatorID)
	if err != nil {
		return nil, err
	}
	out, err := port.Templates(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTeamCall, err)
	}
	out.normalize()
	e.setCachedTemplates(ctx, automatorID, out)
	return out, nil
}

// TeamTemplates 拉取 Automator 模板目录, 刷新缓存并按 agent_teams 填充 UsedBy.
func (e *Engine) TeamTemplates(ctx context.Context, automatorID string) (*TeamTemplates, error) {
	port, err := e.teamPort(automatorID)
	if err != nil {
		return nil, err
	}
	out, err := port.Templates(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTeamCall, err)
	}
	out.normalize()
	e.setCachedTemplates(ctx, automatorID, out)
	if e.st != nil {
		if used, err := e.rs.TemplateWorkspaces(ctx, automatorID); err == nil {
			for i := range out.Templates {
				if ws := used[out.Templates[i].ID]; len(ws) > 0 {
					out.Templates[i].UsedBy = ws
				} else {
					out.Templates[i].UsedBy = nil
				}
			}
		}
	}
	return out, nil
}

// TeamSkills 查询指定模板的 Skill 目录 (校验绝对路径).
func (e *Engine) TeamSkills(ctx context.Context, automatorID, template string) (*TeamSkills, error) {
	port, err := e.teamPort(automatorID)
	if err != nil {
		return nil, err
	}
	template = strings.TrimSpace(template)
	if template == "" || port.Skills == nil {
		return &TeamSkills{Template: template}, nil
	}
	out, err := port.Skills(ctx, template)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTeamCall, err)
	}
	if out.Dir != "" && !filepath.IsAbs(out.Dir) {
		return nil, fmt.Errorf("%w: the template's skills directory must be an absolute path, got %q", ErrTeamCall, out.Dir)
	}
	return out, nil
}

// TeamTemplateCall 调用插件 team.template.<op>, 写操作成功后清理模板缓存.
func (e *Engine) TeamTemplateCall(ctx context.Context, automatorID, op string, params map[string]any) (json.RawMessage, error) {
	port, err := e.teamPort(automatorID)
	if err != nil {
		return nil, err
	}
	if port.Edit == nil {
		return nil, fmt.Errorf("%w: %s cannot edit templates", ErrNoTeam, automatorID)
	}
	// 团队实例归宿主 (agent_teams), 在用与否只有宿主知道, 删除前在此拒绝.
	if name, _ := params["template"].(string); op == "delete" && name != "" && e.st != nil {
		used, err := e.rs.TemplateWorkspaces(ctx, automatorID)
		if err != nil {
			return nil, err
		}
		if ws := used[name]; len(ws) > 0 {
			return nil, &templateInUse{template: name, workspaces: ws}
		}
	}
	out, err := port.Edit(ctx, op, params)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrTeamCall, err)
	}
	if op != "get" {
		e.clearCachedTemplates(automatorID)
	}
	return out, nil
}
