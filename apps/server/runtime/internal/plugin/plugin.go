// Package plugin 是插件宿主: 经常驻 Node.js 子进程 (Sidecar) 装配插件声明的 Role, 工具, Skill, Automator, 引用与路由.
// Role 命名为 <plugin>:<name>, 工具命名为 <plugin>__<tool>; 工作团队管理, 事件投递, 会话权限与宿主能力归宿主.
package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

type Plugin interface {
	// ID 返回符合 ValidID 规则的插件标识.
	ID() string
	Register(r *Registrar) error
}

type Registrar struct {
	plugin string
	prompt string
	roles  []*contrib.Role
	tools  []contrib.ToolDef
	// 显式加入 BaseRole 的写工具完整名
	base       map[string]bool
	skills     []fs.FS
	automators []contrib.Automator
	routes     []pluginRoute
	panes      []contrib.Pane
	views      []contrib.ViewInfo
	mentions   []contrib.MentionKind
	// 清单按语言声明的 Role 显示名与 Automator 文案 (边车登记)
	roleNames      map[string]contrib.Text
	automatorNames map[string]AutomatorNames
	layers         RoleLayers
	opts           Options
}

func (r *Registrar) ToolName(short string) string { return contrib.PluginToolName(r.plugin, short) }

func (r *Registrar) RoleName(short string) string { return r.plugin + ":" + short }

// SetPrompt 声明所有会话共享的插件说明.
func (r *Registrar) SetPrompt(text string) { r.prompt = strings.TrimSpace(text) }

func (r *Registrar) AddTool(short string, d contrib.ToolDef) {
	d.Name = r.ToolName(short)
	r.tools = append(r.tools, d)
}

// MarkBase 将已注册的写工具加入 BaseRole; 只读工具默认全部加入.
func (r *Registrar) MarkBase(short string) {
	if r.base == nil {
		r.base = map[string]bool{}
	}
	r.base[r.ToolName(short)] = true
}

func (r *Registrar) AddRole(s contrib.Role) {
	s.Name = r.RoleName(s.Name)
	r.roles = append(r.roles, &s)
}

// AddSkills 注册 fsys 下的 skills/<name>/SKILL.md (命名 <plugin>:<name>), 仅对列出它们的 Role 可见.
func (r *Registrar) AddSkills(fsys fs.FS) { r.skills = append(r.skills, fsys) }

func (r *Registrar) AutomatorID(short string) string { return r.plugin + ":" + short }

// AddAutomator 声明 Automator: w.ID 写短名 (必填), w.Roles 须为本插件声明的 Role 完整名.
func (r *Registrar) AddAutomator(w contrib.Automator) {
	if w.ID != "" {
		w.ID = r.AutomatorID(w.ID)
	}
	if w.Name == "" {
		w.Name = w.ID
	}
	r.automators = append(r.automators, w)
}

func (r *Registrar) DataChanged(workspaceID int64) {
	r.opts.Host.DataChanged(r.plugin, workspaceID)
}

// Wake 为指定工作空间的本插件 Automator 排入 wake 事件, 投给 OnWake 规则.
func (r *Registrar) Wake(ctx context.Context, automatorShortID string, workspaceID, teamID int64) error {
	id := r.AutomatorID(automatorShortID)
	if !slices.ContainsFunc(r.automators, func(a contrib.Automator) bool { return a.ID == id }) {
		return fmt.Errorf("plugin %s declares no Automator %q", r.plugin, automatorShortID)
	}
	if workspaceID <= 0 {
		return fmt.Errorf("waking Automator %s needs workspace_id", id)
	}
	return r.opts.Host.Wake(ctx, id, workspaceID, teamID)
}

func (r *Registrar) Owner(ctx context.Context, sessionID int64) (*contrib.Owner, error) {
	if sessionID <= 0 {
		return nil, nil
	}
	return r.opts.Host.Owner(ctx, sessionID)
}

func (r *Registrar) Scope(workspaceID, teamID int64, automatorShortID string) (*contrib.AutomatorScope, error) {
	if workspaceID <= 0 {
		return nil, fmt.Errorf("reading the workspace view needs a workspace (the call context has none)")
	}
	id := ""
	if automatorShortID != "" {
		id = r.AutomatorID(automatorShortID)
		if !slices.ContainsFunc(r.automators, func(a contrib.Automator) bool { return a.ID == id }) {
			return nil, fmt.Errorf("plugin %s declares no Automator %q", r.plugin, automatorShortID)
		}
	}
	return r.opts.Host.Scope(workspaceID, teamID, id)
}

// HandlePlugin 在 /plugins/<plugin>/ 命名空间下注册 HTTP 路由; 含 workspaces/{id} 段时派生工作空间作用域.
func (r *Registrar) HandlePlugin(method, sub string, h http.HandlerFunc) {
	r.routes = append(r.routes, pluginRoute{pattern: routePattern(r.plugin, method, sub), handler: h})
}

func routePattern(plugin, method, sub string) string {
	return method + " /plugins/" + plugin + "/" + strings.TrimPrefix(sub, "/")
}

func (r *Registrar) MentionKindName(short string) string { return r.plugin + "/" + short }

// AddMention 登记 @ 引用种类; m.Kind 写短名, 装配时加 <plugin>/ 前缀.
func (r *Registrar) AddMention(m contrib.MentionKind) {
	m.Plugin = r.plugin
	m.Kind = r.MentionKindName(m.Kind)
	r.mentions = append(r.mentions, m)
}

// mentionPattern 校验非空引用键正则必须以 ^ 开头, $ 结尾并可编译.
func mentionPattern(pattern string) error {
	if pattern == "" {
		return nil
	}
	if !strings.HasPrefix(pattern, "^") || !strings.HasSuffix(pattern, "$") {
		return fmt.Errorf("%q must start with ^ and end with $", pattern)
	}
	if _, err := regexp.Compile(pattern); err != nil {
		return fmt.Errorf("%q does not compile as a regular expression: %w", pattern, err)
	}
	return nil
}

// pluginLayerKeys 规定插件提示词分层的允许顺序, 每层至多一次.
var pluginLayerKeys = []string{"function", "expert"}

// RoleLayers 读取插件为指定 Role 提供的系统提示词分层 (经 role.layers 回调).
type RoleLayers func(ctx context.Context, workspaceID int64, template, role string) ([]contrib.PromptLayer, error)

func (r *Registrar) SetRoleLayers(f RoleLayers) { r.layers = f }

type pluginRoute struct {
	pattern string
	handler http.HandlerFunc
}

// Catalog 为只读插件贡献目录 (满足 harness.Catalog), 装卸插件时整体重建替换.
type Catalog struct {
	roles          map[string]*contrib.Role
	skills         map[string]contrib.Skill
	external       fs.FS                         // 全局外部 Skill 根目录
	project        func(workspaceID int64) fs.FS // 工作空间项目 Skill 根目录
	routes         []pluginRoute
	mux            *http.ServeMux
	panes          []contrib.Pane
	views          []contrib.ViewInfo
	mentions       []contrib.MentionKind
	prompts        []contrib.PluginPrompt
	layers         map[string]RoleLayers
	roleNames      map[string]contrib.Text
	automatorNames map[string]AutomatorNames

	warnMu sync.Mutex
	warned map[string]bool
}

func (c *Catalog) Panes() []contrib.Pane {
	return slices.Clone(c.panes)
}

func (c *Catalog) Views() []contrib.ViewInfo {
	return slices.Clone(c.views)
}

func (c *Catalog) Mentions() []contrib.MentionKind {
	return slices.Clone(c.mentions)
}

func (c *Catalog) PluginPrompts() []contrib.PluginPrompt { return slices.Clone(c.prompts) }

func (c *Catalog) Mention(kind string) (contrib.MentionKind, bool) {
	for _, m := range c.mentions {
		if m.Kind == kind {
			return m, true
		}
	}
	return contrib.MentionKind{}, false
}

// RoleLayers 向 Role 所属插件查询系统提示词分层; 非插件 Role 或未登记时返回 nil.
func (c *Catalog) RoleLayers(ctx context.Context, workspaceID int64, template, role string) ([]contrib.PromptLayer, error) {
	plugin, _, ok := strings.Cut(role, ":")
	if !ok {
		return nil, nil
	}
	f := c.layers[plugin]
	if f == nil {
		return nil, nil
	}
	return f(ctx, workspaceID, template, role)
}

// ServeHTTP 伺服管理接口之外的 /plugins/ 插件路由.
func (c *Catalog) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if c.mux == nil {
		http.NotFound(w, r)
		return
	}
	c.mux.ServeHTTP(w, r)
}

func (c *Catalog) buildMux() {
	mux := http.NewServeMux()
	for _, rt := range c.routes {
		mux.HandleFunc(rt.pattern, rt.handler)
	}
	c.mux = mux
}

type AutomatorNames struct {
	Name        contrib.Text
	Description contrib.Text
}

// RoleDisplayName 返回 Role 在指定语言下的显示名, 未按语言声明时 ok 为 false.
func (c *Catalog) RoleDisplayName(name, locale string) (string, bool) {
	t, ok := c.roleNames[name]
	if !ok || t.IsZero() {
		return "", false
	}
	return t.In(locale), true
}

// AutomatorText 返回 Automator 在指定语言下的名称与说明, 未按语言声明时 ok 为 false.
func (c *Catalog) AutomatorText(id, locale string) (name, description string, ok bool) {
	n, ok := c.automatorNames[id]
	if !ok {
		return "", "", false
	}
	return n.Name.In(locale), n.Description.In(locale), true
}

func (c *Catalog) Role(name string) (*contrib.Role, bool) {
	r, ok := c.roles[name]
	return r, ok
}

func (c *Catalog) Roles() []*contrib.Role {
	return slices.SortedFunc(maps.Values(c.roles), func(a, b *contrib.Role) int { return strings.Compare(a.Name, b.Name) })
}

// externalSkills 读取全局外部 Skill. ponytail: 每次调用直接读盘以使改动下一轮生效, 数量增长后再按修改时间缓存.
func (c *Catalog) externalSkills() []contrib.Skill {
	if c.external == nil {
		return nil
	}
	skills, errs := contrib.ScanSkills(c.external, "", contrib.SkillScopeGlobal)
	for _, err := range errs {
		c.warnOnce("external skill skipped", err)
	}
	return skills
}

// ProjectSkills 实时读取工作空间目录下的项目 Skill, 对该工作空间内全部 Role 可见.
func (c *Catalog) ProjectSkills(workspaceID int64) []contrib.Skill {
	if c.project == nil || workspaceID <= 0 {
		return nil
	}
	fsys := c.project(workspaceID)
	if fsys == nil {
		return nil
	}
	skills, errs := contrib.ScanSkills(fsys, "", contrib.SkillScopeProject)
	for _, err := range errs {
		c.warnOnce("project skill in the workspace directory skipped", err, "workspace", workspaceID)
	}
	return skills
}

// warnOnce 对重复出现的不合规文件仅记一次日志.
func (c *Catalog) warnOnce(msg string, err error, args ...any) {
	key := fmt.Sprint(msg, err, args)
	c.warnMu.Lock()
	defer c.warnMu.Unlock()
	if !c.warned[key] {
		c.warned[key] = true
		slog.Warn(msg, append(args, "err", err)...)
	}
}

// Skills 返回全部插件 Skill 与全局外部 Skill (按名排序, 不含工作空间项目 Skill).
func (c *Catalog) Skills() []contrib.Skill {
	out := slices.AppendSeq(c.externalSkills(), maps.Values(c.skills))
	slices.SortFunc(out, bySkillName)
	return out
}

func (c *Catalog) Skill(name string) (contrib.Skill, bool) {
	for _, s := range c.Skills() {
		if s.Name == name {
			return s, true
		}
	}
	return contrib.Skill{}, false
}

// SkillsFor 返回 r 在工作空间内可见的 Skill (按名排序): 项目 Skill 同名优先, 其次全局 Skill 与 r 声明的插件 Skill.
func (c *Catalog) SkillsFor(r *contrib.Role, workspaceID int64) []contrib.Skill {
	out := c.ProjectSkills(workspaceID)
	local := map[string]bool{}
	for _, s := range out {
		local[s.Name] = true
	}
	for _, s := range c.Skills() {
		if !local[s.Name] && (s.Scope == contrib.SkillScopeGlobal || slices.Contains(r.Skills, s.Name)) {
			out = append(out, s)
		}
	}
	slices.SortFunc(out, bySkillName)
	return out
}

func bySkillName(a, b contrib.Skill) int { return strings.Compare(a.Name, b.Name) }

var pluginNameRE = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// ValidID 校验插件 id 或 Role 短名 (小写字母开头, 仅含小写字母, 数字与连字符).
func ValidID(id string) bool { return pluginNameRE.MatchString(id) }

type Options struct {
	Host           contrib.Host
	ExternalSkills fs.FS
	// ProjectSkills 返回工作空间目录的受限 fs.FS (符号链接不可越界, 见 fsx.DirFS).
	ProjectSkills func(workspaceID int64) fs.FS
	// Refresh 在边车返回 manifest_changed: true 时触发重读清单并重装配 (不重启边车).
	Refresh func(ctx context.Context, plugin string) error
}

// AssembleWith 装配插件并将工具注册进 tools (须已含内置工具); 内置 BaseRole 始终存在.
func AssembleWith(opts Options, tools *contrib.ToolRegistry, plugins ...Plugin) (*Catalog, []contrib.Automator, error) {
	base := contrib.BaseRole
	cat := &Catalog{roles: map[string]*contrib.Role{contrib.BaseRoleName: base}, skills: map[string]contrib.Skill{}, layers: map[string]RoleLayers{},
		roleNames: map[string]contrib.Text{}, automatorNames: map[string]AutomatorNames{},
		external: opts.ExternalSkills, project: opts.ProjectSkills, warned: map[string]bool{}}
	var automators []contrib.Automator
	var baseTools []string
	seen, automatorIDs := map[string]bool{}, map[string]bool{}
	paneKeys, mentionKinds := map[string]bool{}, map[string]bool{}
	for _, p := range plugins {
		if !ValidID(p.ID()) || seen[p.ID()] {
			return nil, nil, fmt.Errorf("plugin name %q is invalid or a duplicate", p.ID())
		}
		seen[p.ID()] = true
		reg := &Registrar{plugin: p.ID(), opts: opts}
		if err := p.Register(reg); err != nil {
			return nil, nil, fmt.Errorf("plugin %s could not be assembled: %w", p.ID(), err)
		}
		if reg.prompt != "" {
			cat.prompts = append(cat.prompts, contrib.PluginPrompt{Plugin: p.ID(), Text: reg.prompt})
		}
		cat.routes = append(cat.routes, reg.routes...)
		for _, pn := range reg.panes {
			if paneKeys[pn.Plugin+"/"+pn.Key] {
				return nil, nil, fmt.Errorf("plugin %s section %q duplicates an existing section", p.ID(), pn.Key)
			}
			paneKeys[pn.Plugin+"/"+pn.Key] = true
			cat.panes = append(cat.panes, pn)
		}
		for _, vw := range reg.views {
			// 视图与分区共用 <plugin>/<key> 命名空间
			if paneKeys[vw.Plugin+"/"+vw.Key] {
				return nil, nil, fmt.Errorf("plugin %s view %q duplicates an existing section or view", p.ID(), vw.Key)
			}
			paneKeys[vw.Plugin+"/"+vw.Key] = true
			cat.views = append(cat.views, vw)
		}
		for _, m := range reg.mentions {
			// 短名嵌入 @{<plugin>/<short>:key}, 约束与插件 id 相同
			short := strings.TrimPrefix(m.Kind, p.ID()+"/")
			if !pluginNameRE.MatchString(short) {
				return nil, nil, fmt.Errorf("plugin %s mention kind %q is invalid (lowercase letters, digits, hyphens)", p.ID(), short)
			}
			if mentionKinds[m.Kind] {
				return nil, nil, fmt.Errorf("plugin %s mention kind %q is a duplicate", p.ID(), short)
			}
			if m.Search == nil || m.Resolve == nil {
				return nil, nil, fmt.Errorf("plugin %s mention kind %q needs both Search and Resolve", p.ID(), short)
			}
			if m.View != "" && !slices.ContainsFunc(reg.views, func(v contrib.ViewInfo) bool { return v.Key == m.View }) {
				return nil, nil, fmt.Errorf("plugin %s mention kind %q opens view %q, which is not declared", p.ID(), short, m.View)
			}
			if err := mentionPattern(m.Pattern); err != nil {
				return nil, nil, fmt.Errorf("plugin %s mention kind %q: invalid pattern: %w", p.ID(), short, err)
			}
			if m.Label.IsZero() {
				m.Label = contrib.TextOf(short)
			}
			mentionKinds[m.Kind] = true
			cat.mentions = append(cat.mentions, m)
		}
		for _, d := range reg.tools {
			if err := tools.Register(d); err != nil {
				return nil, nil, fmt.Errorf("Plugin %s: %w", p.ID(), err)
			}
			if d.ReadOnly || reg.base[d.Name] {
				baseTools = append(baseTools, d.Name)
			}
		}
		if reg.layers != nil {
			cat.layers[p.ID()] = reg.layers
		}
		for name, text := range reg.roleNames {
			cat.roleNames[name] = text
		}
		for id, names := range reg.automatorNames {
			cat.automatorNames[id] = names
		}
		for _, fsys := range reg.skills {
			skills, err := contrib.LoadSkills(fsys, p.ID()+":", contrib.SkillScopePlugin)
			if err != nil {
				return nil, nil, fmt.Errorf("Plugin %s: %w", p.ID(), err)
			}
			for _, s := range skills {
				if _, dup := cat.skills[s.Name]; dup {
					return nil, nil, fmt.Errorf("duplicate skill %s", s.Name)
				}
				cat.skills[s.Name] = s
			}
		}
		for _, r := range reg.roles {
			if !ValidID(strings.TrimPrefix(r.Name, p.ID()+":")) {
				return nil, nil, fmt.Errorf("plugin %s role %q: a role name is lowercase letters, digits and hyphens", p.ID(), r.Name)
			}
			if _, dup := cat.roles[r.Name]; dup {
				return nil, nil, fmt.Errorf("duplicate role %s", r.Name)
			}
			cat.roles[r.Name] = r
		}
		for _, w := range reg.automators {
			if w.ID == "" {
				return nil, nil, fmt.Errorf("plugin %s Automator %q declares no id (the stable identifier switches refer to it by)", p.ID(), w.Name)
			}
			if err := contrib.ValidateAutomatorID(w.ID); err != nil {
				return nil, nil, fmt.Errorf("Plugin %s: %w", p.ID(), err)
			}
			for _, r := range w.Rules {
				if err := contrib.ValidateRuleName(r.Name); err != nil {
					return nil, nil, fmt.Errorf("plugin %s Automator %s: %w", p.ID(), w.ID, err)
				}
			}
			for _, name := range w.Roles {
				if !slices.ContainsFunc(reg.roles, func(r *contrib.Role) bool { return r.Name == name }) {
					return nil, nil, fmt.Errorf("plugin %s Automator %s: %q in roles is not a role this plugin declares", p.ID(), w.ID, name)
				}
			}
			if automatorIDs[w.ID] {
				return nil, nil, fmt.Errorf("duplicate Automator id %s", w.ID)
			}
			automatorIDs[w.ID] = true
			automators = append(automators, w)
		}
	}
	if len(baseTools) > 0 {
		cat.roles[contrib.BaseRoleName] = contrib.WithTools(base, baseTools...)
	}
	if err := cat.validate(tools); err != nil {
		return nil, nil, err
	}
	cat.buildMux()
	return cat, automators, nil
}

func (c *Catalog) validate(tools *contrib.ToolRegistry) error {
	for _, r := range c.roles {
		refs := contrib.ParseTools(r.Tools)
		for _, t := range refs.Tools {
			if strings.HasSuffix(t, ".*") {
				if _, _, ok := contrib.ParseToolGroup(t); !ok {
					return fmt.Errorf("role %s refers to invalid tool group %q", r.Name, t)
				}
				continue
			}
			if strings.HasPrefix(t, contrib.ToolMCPPrefix) {
				rest := strings.TrimPrefix(t, contrib.ToolMCPPrefix)
				srv, name, ok := strings.Cut(rest, "__")
				if !ok || srv == "" || name == "" {
					return fmt.Errorf("role %s refers to invalid MCP tool %q", r.Name, t)
				}
				continue
			}
			if _, ok := tools.Get(t); !ok {
				return fmt.Errorf("role %s refers to tool %q, which is not registered", r.Name, t)
			}
		}
		for _, n := range refs.Spawnable {
			if _, ok := c.roles[n]; !ok {
				return fmt.Errorf("role %s: SessionSpawn(...) names role %q, which does not exist", r.Name, n)
			}
		}
		for _, n := range r.Skills {
			if _, ok := c.skills[n]; !ok {
				return fmt.Errorf("role %s refers to skill %q, which does not exist", r.Name, n)
			}
		}
		if r.Form != nil {
			if err := checkForm(r.Form); err != nil {
				return fmt.Errorf("role %s: invalid form: %w", r.Name, err)
			}
		}
	}
	return nil
}

// checkForm 校验表单 Role 的项 schema: 必须为合法 JSON Schema 对象且 Key 为必填属性.
func checkForm(f *contrib.Form) error {
	if _, err := contrib.CompileToolSchema(f.Item); err != nil || len(f.Item) == 0 {
		return fmt.Errorf("the item schema does not compile: %v", err)
	}
	var item struct {
		Type       string                     `json:"type"`
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	if err := json.Unmarshal(f.Item, &item); err != nil || item.Type != "object" {
		return errors.New("an item is an object")
	}
	if f.Key == "" || item.Properties[f.Key] == nil || !slices.Contains(item.Required, f.Key) {
		return fmt.Errorf("the key %q is a required property of an item", f.Key)
	}
	return nil
}
