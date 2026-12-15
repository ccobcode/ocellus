package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// Protocol 为宿主要求的插件协议版本 (plugin.json 的 protocol 须匹配).
const Protocol = 8

// Sidecar 表示常驻 Node.js 边车插件; 装卸与热重载经 Manager 替换实例, 清单变更经 Refresh 在原进程内重读.
type Sidecar struct {
	cfg      Config
	dir      string
	skills   string // Skill 暂存目录 (<SkillsRoot>/<id>), 未声明 skills 时为空
	restore  func() // 新实例未能接管时换回上一份 Skill 暂存, 由 discard 调用
	proc     *process
	mu       sync.RWMutex // 保护 manifest
	manifest Manifest
	launch   *Launch
	database string // 经 OCELLUS_PLUGIN_DATABASE_URL 传入的独立 schema 连接串
	enabled  atomic.Bool
}

// 管理接口与前端产物占用 /plugins/ 下的保留 id 与首段路径, 加载时拒绝冲突插件.
var (
	reservedIDs           = []string{"install", "installed"}
	reservedRouteSegments = map[string]string{
		"enable":  "POST /plugins/<id>/enable",
		"disable": "POST /plugins/<id>/disable",
		"reload":  "POST /plugins/<id>/reload",
		"assets":  "GET /plugins/<id>/assets/*",
	}
)

// checkRoutes 校验插件路由: 拒绝保留首段, 约束 {id} 仅紧跟 workspaces/, 并在空 ServeMux 试注册以提前捕获 panic.
func checkRoutes(id string, routes []Route) error {
	mux := http.NewServeMux()
	for _, rt := range routes {
		first, _, _ := strings.Cut(strings.TrimPrefix(rt.Path, "/"), "/")
		if endpoint, ok := reservedRouteSegments[first]; ok {
			return fmt.Errorf("plugin %s route %s (%s): the first segment %q is reserved for the host's %s (reserved: %s); use another path",
				id, rt.Name, rt.Path, first, strings.ReplaceAll(endpoint, "<id>", id), strings.Join(slices.Sorted(maps.Keys(reservedRouteSegments)), ", "))
		}
		// 工作空间作用域由 workspaces/{id} 派生, 禁止其他位置使用 {id}
		segs := strings.Split(strings.TrimPrefix(rt.Path, "/"), "/")
		for i, seg := range segs {
			if (seg == "{id}" || seg == "{id...}") && (i == 0 || segs[i-1] != "workspaces") {
				return fmt.Errorf("plugin %s route %s (%s): the path parameter {id} can only follow workspaces/ (it is the workspace id); give other parameters another name", id, rt.Name, rt.Path)
			}
		}
		if err := tryHandle(mux, routePattern(id, routeMethod(rt), rt.Path)); err != nil {
			return fmt.Errorf("plugin %s route %s (%s %s) cannot be mounted: %w", id, rt.Name, routeMethod(rt), rt.Path, err)
		}
	}
	return nil
}

func routeMethod(rt Route) string {
	if rt.Method == "" {
		return http.MethodGet
	}
	return rt.Method
}

// 剥离 ServeMux panic 信息中的宿主源码位置
var registeredAt = regexp.MustCompile(` \(registered at [^)]*\)`)

// tryHandle 将 ServeMux.HandleFunc 的 panic 转为错误.
func tryHandle(mux *http.ServeMux, pattern string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = errors.New(strings.Join(strings.Fields(registeredAt.ReplaceAllString(fmt.Sprint(v), "")), " "))
		}
	}()
	mux.HandleFunc(pattern, func(http.ResponseWriter, *http.Request) {})
	return nil
}

// ReadConfig 仅读取并校验 plugin.json, 不启动边车进程.
func ReadConfig(dir string) (Config, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Config{}, fmt.Errorf("read %s/plugin.json: %w", dir, err)
	}
	if cfg.ID == "" {
		return Config{}, fmt.Errorf("%s: plugin.json has no id", dir)
	}
	return cfg, nil
}

// pluginPath 将 plugin.json 声明的相对路径解析为插件目录内的路径: 拒绝绝对路径与 "..",
// 已存在的路径再经符号链接解析后仍须落在插件目录内; 尚不存在的路径原样返回, 由调用方按缺失处理.
func pluginPath(dir, rel string) (string, error) {
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("%q is not a path inside the plugin directory", rel)
	}
	full := filepath.Join(dir, rel)
	real, err := filepath.EvalSymlinks(full)
	if errors.Is(err, fs.ErrNotExist) {
		return full, nil
	}
	if err != nil {
		return "", err
	}
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	if !underDir(root, real) {
		return "", fmt.Errorf("%q leads outside the plugin directory", rel)
	}
	return full, nil
}

// Load 校验 plugin.json 与协议版本, 执行迁移 (若声明) 并启动边车; Skill 暂存由 Manager.load 完成.
func Load(ctx context.Context, dir string, launch *Launch) (*Sidecar, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	cfg, err := ReadConfig(dir)
	if err != nil {
		return nil, err
	}
	if cfg.Entry == "" {
		return nil, fmt.Errorf("%s: entry is required", dir)
	}
	if cfg.Protocol != Protocol {
		return nil, fmt.Errorf("plugin %s declares protocol %d, but the host only speaks protocol %d; upgrade the plugin or the host and try again", cfg.ID, cfg.Protocol, Protocol)
	}
	for field, rel := range map[string]string{"entry": cfg.Entry, "skills": cfg.Skills, "migrations": cfg.Migrations} {
		if rel == "" {
			continue
		}
		if _, err := pluginPath(dir, rel); err != nil {
			return nil, fmt.Errorf("plugin %s: %s: %w", cfg.ID, field, err)
		}
	}
	p := &Sidecar{cfg: cfg, dir: dir, launch: launch}
	if cfg.Migrations != "" {
		if p.database, err = migrateDatabase(ctx, cfg, dir, launch); err != nil {
			return nil, err
		}
	}
	if err := p.start(ctx); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *Sidecar) ID() string { return p.cfg.ID }

func (p *Sidecar) env() map[string]string {
	out := map[string]string{}
	if p.launch != nil {
		maps.Copy(out, p.launch.Env)
	}
	if p.database != "" {
		out["OCELLUS_PLUGIN_DATABASE_URL"] = p.database
	}
	out["OCELLUS_PLUGIN_ID"] = p.cfg.ID
	out["OCELLUS_PLUGIN_ROOT"] = p.dir
	if root := out["OCELLUS_PLUGIN_DATA_ROOT"]; root != "" {
		out["OCELLUS_PLUGIN_DATA_DIR"] = filepath.Join(root, p.cfg.ID)
	}
	return out
}

func (p *Sidecar) start(ctx context.Context) error {
	proc, err := startProcess(ctx, p.cfg, p.dir, p.env())
	if err != nil {
		return err
	}
	manifest, err := readManifest(ctx, p.cfg, proc)
	if err != nil {
		proc.kill()
		return err
	}
	p.proc, p.manifest = proc, manifest
	p.enabled.Store(true)
	return nil
}

// manifestWait 为读取 plugin.manifest 的超时上限 (测试可覆写).
var manifestWait = 10 * time.Second

// readManifest 请求并校验插件清单 (仅允许 agent/window 顶层键, 路由, 工具 schema, Automator 与 toolContracts).
func readManifest(ctx context.Context, cfg Config, proc *process) (Manifest, error) {
	id := cfg.ID
	ctx, cancel := context.WithTimeout(ctx, manifestWait)
	defer cancel()
	var raw json.RawMessage
	if err := proc.call(ctx, "plugin.manifest", nil, nil, &raw); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Manifest{}, fmt.Errorf("plugin %s did not answer with its manifest within %s", id, manifestWait)
		}
		return Manifest{}, err
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return Manifest{}, fmt.Errorf("plugin %s: the manifest is not an object: %w", id, err)
	}
	for key := range top {
		if key != "agent" && key != "window" {
			return Manifest{}, fmt.Errorf("plugin %s: the manifest's top level has only agent and window, not %q", id, key)
		}
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return Manifest{}, fmt.Errorf("plugin %s manifest: %w", id, err)
	}
	if err := checkRoutes(id, manifest.Window.Routes); err != nil {
		return Manifest{}, err
	}
	for _, t := range manifest.Agent.Tools {
		if err := checkSchema(t.Schema); err != nil {
			return Manifest{}, fmt.Errorf("plugin %s tool %s parameter schema: %w", id, t.Name, err)
		}
	}
	if err := checkAutomators(manifest.Agent.Automators); err != nil {
		return Manifest{}, fmt.Errorf("plugin %s: %w", id, err)
	}
	for i := range manifest.Agent.Roles {
		role := &manifest.Agent.Roles[i]
		contracts, err := contractsOf(id, manifest.Agent.Tools, *role)
		if err != nil {
			return Manifest{}, fmt.Errorf("plugin %s role %s toolContracts: %w", id, role.Name, err)
		}
		role.contracts = contracts
	}
	return manifest, nil
}

// checkSchema 校验工具参数 schema 须为可编译的 object JSON Schema (缺省时宿主补为 {"type":"object"}).
func checkSchema(raw json.RawMessage) error {
	if !present(raw) {
		return nil
	}
	var head struct {
		Type any `json:"type"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return err
	}
	if head.Type != "object" {
		return fmt.Errorf("type must be object, got %v", head.Type)
	}
	_, err := contrib.CompileToolSchema(raw)
	return err
}

// Refresh 向存活边车重读清单并执行 apply 重装配, 失败时回滚旧清单; 调用方须串行调用且未占用该边车槽位.
func (p *Sidecar) Refresh(ctx context.Context, apply func() error) error {
	if !p.enabled.Load() {
		return fmt.Errorf("plugin %s was unloaded", p.cfg.ID)
	}
	manifest, err := readManifest(ctx, p.cfg, p.proc)
	if err != nil {
		return fmt.Errorf("reread the manifest of plugin %s: %w", p.cfg.ID, err)
	}
	p.mu.Lock()
	old := p.manifest
	p.manifest = manifest
	p.mu.Unlock()
	if err := apply(); err != nil {
		p.mu.Lock()
		p.manifest = old
		p.mu.Unlock()
		return err
	}
	return nil
}

func (p *Sidecar) Register(r *Registrar) error {
	p.mu.RLock()
	manifest := p.manifest
	p.mu.RUnlock()
	r.SetPrompt(manifest.Agent.Prompt)
	for _, def := range manifest.Agent.Tools {
		def := def
		r.AddTool(def.Name, contrib.ToolDef{
			Description: def.Description, Schema: def.Schema, ReadOnly: def.ReadOnly,
			Concurrent: def.Concurrent, Timeout: time.Duration(def.Timeout) * time.Second, NoTimeout: def.NoTimeout,
			Call: func(ctx context.Context, env contrib.ToolEnv, input json.RawMessage) contrib.ToolResult {
				return p.toolCall(ctx, r, def.Name, env, input)
			},
		})
		if def.Base {
			r.MarkBase(def.Name)
		}
	}
	for _, spec := range manifest.Agent.Roles {
		spec := spec
		prompt := spec.Prompt
		if spec.PromptFile != "" {
			path, err := pluginPath(p.dir, spec.PromptFile)
			if err != nil {
				return fmt.Errorf("the prompt of role %s: %w", spec.Name, err)
			}
			body, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("read the prompt of role %s: %w", spec.Name, err)
			}
			prompt = string(body)
		}
		r.AddRole(contrib.Role{
			Name: spec.Name, DisplayName: spec.DisplayName.Default(), Icon: spec.Icon, Description: spec.Description, Prompt: prompt,
			Tools: spec.ToolRefs, ToolContracts: spec.contracts, Skills: spec.Skills, MaxTurns: spec.MaxTurns,
			RoundTimeout: time.Duration(spec.RoundTimeout) * time.Second,
			Model:        spec.Model, Thinking: spec.Thinking, Effort: spec.Effort,
		})
		if !spec.DisplayName.IsZero() {
			if r.roleNames == nil {
				r.roleNames = map[string]contrib.Text{}
			}
			r.roleNames[r.RoleName(spec.Name)] = spec.DisplayName
		}
	}
	if p.skills != "" {
		r.AddSkills(contrib.SkillsAt(os.DirFS(p.skills), p.skills))
	}
	for _, spec := range manifest.Agent.Automators {
		out := contrib.Automator{ID: spec.ID, Name: spec.Name.Default(), Description: spec.Description.Default(), Roles: spec.Roles}
		if spec.ID != "" {
			if r.automatorNames == nil {
				r.automatorNames = map[string]AutomatorNames{}
			}
			r.automatorNames[r.AutomatorID(spec.ID)] = AutomatorNames{Name: textOr(spec.Name, r.AutomatorID(spec.ID)), Description: spec.Description}
		}
		if spec.Team {
			out.Team = p.team(r, spec.ID)
		}
		for _, rule := range spec.Rules {
			rule := rule
			on, err := triggerOf(rule.On)
			if err != nil {
				return fmt.Errorf("Automator %s rule %s: %w", spec.ID, rule.Name, err)
			}
			when, err := whenOf(rule)
			if err != nil {
				return fmt.Errorf("Automator %s rule %s: %w", spec.ID, rule.Name, err)
			}
			out.Rules = append(out.Rules, contrib.Rule{
				Name: rule.Name, On: on, When: when,
				Do: func(ctx context.Context, s *contrib.AutomatorScope, ev contrib.AutomatorEvent) ([]contrib.Action, error) {
					return p.automatorCall(ctx, r, spec.ID, rule.Name, s, ev)
				},
			})
		}
		for _, h := range spec.Hooks {
			h := h
			out.Hooks = append(out.Hooks, contrib.Hook{
				Name: h.Name, Event: contrib.HookEvent(h.Event), Matcher: h.Matcher,
				Timeout: time.Duration(h.Timeout) * time.Second,
				Handle: func(ctx context.Context, in contrib.HookInput) (contrib.HookOutput, error) {
					return p.hookCall(ctx, r, spec.ID, h.Name, in)
				},
			})
		}
		r.AddAutomator(out)
	}
	// 声明团队模板的插件提供 Role 提示词分层
	if slices.ContainsFunc(manifest.Agent.Automators, func(a Automator) bool { return a.Team }) {
		r.SetRoleLayers(func(ctx context.Context, workspaceID int64, template, role string) ([]contrib.PromptLayer, error) {
			return p.roleLayers(ctx, r, workspaceID, template, role)
		})
	}
	for _, route := range manifest.Window.Routes {
		route := route
		names := pathNames(route.Path)
		r.HandlePlugin(routeMethod(route), route.Path, func(w http.ResponseWriter, req *http.Request) {
			p.httpCall(w, req, r, route.Name, names)
		})
	}
	for _, pane := range manifest.Window.Panes {
		pane.Plugin = r.plugin
		r.panes = append(r.panes, pane)
	}
	for _, view := range manifest.Window.Views {
		view.Plugin = r.plugin
		r.views = append(r.views, view)
	}
	for _, m := range manifest.Agent.Mentions {
		short := m.Kind
		m.Search = func(ctx context.Context, workspaceID int64, query string, limit int) ([]contrib.MentionItem, error) {
			return p.mentionSearch(ctx, r, short, workspaceID, query, limit)
		}
		m.Resolve = func(ctx context.Context, workspaceID int64, keys []string) (map[string]*contrib.MentionEntry, error) {
			return p.mentionResolve(ctx, r, short, workspaceID, keys)
		}
		r.AddMention(m)
	}
	return nil
}

func (p *Sidecar) mentionSearch(ctx context.Context, r *Registrar, kind string, workspaceID int64, query string, limit int) ([]contrib.MentionItem, error) {
	if !p.enabled.Load() {
		return nil, fmt.Errorf("plugin %s was unloaded", p.cfg.ID)
	}
	var out struct {
		Items []contrib.MentionItem `json:"items"`
	}
	params := withLocaleParam(ctx, map[string]any{"kind": kind, "query": query, "limit": limit, "workspace_id": workspaceID})
	if err := p.proc.call(ctx, "mention.search", params, workspaceScope(r, workspaceID), &out); err != nil {
		return nil, err
	}
	return out.Items, nil
}

// mentionResolve 按键批量解析引用条目, 忽略未请求的键; 字符串 content 原样透传, 其余保留 JSON.
func (p *Sidecar) mentionResolve(ctx context.Context, r *Registrar, kind string, workspaceID int64, keys []string) (map[string]*contrib.MentionEntry, error) {
	if !p.enabled.Load() {
		return nil, fmt.Errorf("plugin %s was unloaded", p.cfg.ID)
	}
	var out struct {
		Entries map[string]struct {
			Label   string          `json:"label"`
			Hint    string          `json:"hint"`
			Meta    json.RawMessage `json:"meta"`
			Content json.RawMessage `json:"content"`
		} `json:"entries"`
	}
	params := withLocaleParam(ctx, map[string]any{"kind": kind, "keys": keys, "workspace_id": workspaceID})
	if err := p.proc.call(ctx, "mention.resolve", params, workspaceScope(r, workspaceID), &out); err != nil {
		return nil, err
	}
	entries := map[string]*contrib.MentionEntry{}
	for _, key := range keys {
		e, ok := out.Entries[key]
		if !ok {
			continue
		}
		entry := &contrib.MentionEntry{MentionItem: contrib.MentionItem{Key: key, Label: e.Label, Hint: e.Hint}}
		if present(e.Meta) {
			entry.Meta = e.Meta
		}
		var text string
		if err := json.Unmarshal(e.Content, &text); err == nil {
			entry.Content = text
		} else if present(e.Content) {
			entry.Content = e.Content
		}
		entries[key] = entry
	}
	return entries, nil
}

// team 构造团队模板端口 (team.templates, team.skills, team.template.*).
func (p *Sidecar) team(r *Registrar, automatorID string) *contrib.TeamPort {
	call := func(ctx context.Context, method string, params map[string]any, out any) error {
		if !p.enabled.Load() {
			return fmt.Errorf("plugin %s was unloaded", p.cfg.ID)
		}
		params["automator"] = automatorID
		return p.proc.call(ctx, method, withLocaleParam(ctx, params), workspaceScope(r, 0), out)
	}
	return &contrib.TeamPort{
		Templates: func(ctx context.Context) (*contrib.TeamTemplates, error) {
			var out contrib.TeamTemplates
			if err := call(ctx, "team.templates", map[string]any{}, &out); err != nil {
				return nil, err
			}
			return &out, nil
		},
		Skills: func(ctx context.Context, template string) (*contrib.TeamSkills, error) {
			var out contrib.TeamSkills
			if err := call(ctx, "team.skills", map[string]any{"template": template}, &out); err != nil {
				return nil, err
			}
			return &out, nil
		},
		Edit: func(ctx context.Context, op string, params map[string]any) (json.RawMessage, error) {
			var out json.RawMessage
			if err := call(ctx, "team.template."+op, params, &out); err != nil {
				return nil, err
			}
			return p.afterChange(ctx, r, out), nil
		},
	}
}

// afterChange 在插件返回 manifest_changed: true 时触发 Refresh 重装配, 失败时附加 refresh_error.
func (p *Sidecar) afterChange(ctx context.Context, r *Registrar, out json.RawMessage) json.RawMessage {
	var flag struct {
		ManifestChanged bool `json:"manifest_changed"`
	}
	if r.opts.Refresh == nil || json.Unmarshal(out, &flag) != nil || !flag.ManifestChanged {
		return out
	}
	err := r.opts.Refresh(ctx, p.cfg.ID)
	if err == nil {
		return out
	}
	slog.Warn("plugin manifest changed but the host could not reassemble", "plugin", p.cfg.ID, "err", err)
	var obj map[string]json.RawMessage
	if json.Unmarshal(out, &obj) != nil {
		return out
	}
	obj["refresh_error"], _ = json.Marshal(err.Error())
	raw, _ := json.Marshal(obj)
	return raw
}

// roleLayers 调用插件 role.layers 并校验分层键按 pluginLayerKeys 顺序且至多出现一次.
func (p *Sidecar) roleLayers(ctx context.Context, r *Registrar, workspaceID int64, template, role string) ([]contrib.PromptLayer, error) {
	if !p.enabled.Load() {
		return nil, fmt.Errorf("plugin %s was unloaded", p.cfg.ID)
	}
	var out struct {
		Layers []contrib.PromptLayer `json:"layers"`
	}
	params := withLocaleParam(ctx, map[string]any{"workspace_id": workspaceID, "role": role})
	if template != "" {
		params["template"] = template
	}
	if err := p.proc.call(ctx, "role.layers", params, workspaceScope(r, workspaceID), &out); err != nil {
		return nil, err
	}
	next := 0
	for _, l := range out.Layers {
		i := slices.Index(pluginLayerKeys, l.Key)
		if i < next {
			return nil, fmt.Errorf("plugin %s gave invalid prompt layers: the keys go in the order %s, each at most once; got %q",
				p.cfg.ID, strings.Join(pluginLayerKeys, ", "), l.Key)
		}
		next = i + 1
	}
	return out.Layers, nil
}

func present(raw json.RawMessage) bool { return len(raw) > 0 && string(raw) != "null" }

// checkAutomators 校验 Automator 规则订阅, when 过滤条件与 hook 事件名.
func checkAutomators(automators []Automator) error {
	for _, a := range automators {
		for _, rule := range a.Rules {
			on, err := triggerOf(rule.On)
			if err == nil {
				err = on.Validate()
			}
			if err == nil {
				_, err = whenOf(rule)
			}
			if err != nil {
				return fmt.Errorf("Automator %s rule %s: %w", a.ID, rule.Name, err)
			}
		}
		for _, h := range a.Hooks {
			if !contrib.HookEvent(h.Event).Valid() {
				return fmt.Errorf("Automator %s hook %s: unknown event %q", a.ID, h.Name, h.Event)
			}
		}
	}
	return nil
}

// triggerOf 将清单 Trigger 转为 contrib.Trigger, 要求五种订阅恰选其一.
func triggerOf(t Trigger) (contrib.Trigger, error) {
	var out []contrib.Trigger
	if t.Automator != "" {
		if t.Automator != contrib.KindActionFailed {
			return contrib.Trigger{}, fmt.Errorf("the automator subscription can only be %q, got %q", contrib.KindActionFailed, t.Automator)
		}
		out = append(out, contrib.OnActionFailed())
	}
	if t.Hook != "" {
		out = append(out, contrib.OnHook(t.Hook, t.Tools...))
	} else if len(t.Tools) > 0 {
		return contrib.Trigger{}, fmt.Errorf("tools only goes with a hook subscription")
	}
	if t.Domain != "" {
		out = append(out, contrib.OnDomain(t.Domain))
	}
	if t.Every > 0 {
		out = append(out, contrib.Every(time.Duration(t.Every)*time.Second))
	}
	if t.Wake {
		out = append(out, contrib.OnWake())
	}
	switch len(out) {
	case 0:
		return contrib.Trigger{}, fmt.Errorf("no subscription (hook, domain, every, wake or automator)")
	case 1:
		return out[0], nil
	}
	return contrib.Trigger{}, fmt.Errorf("a rule subscribes to exactly one kind (hook, domain, every, wake, automator), got %d", len(out))
}

// whenOf 解析规则 when 条件 (仅 hook 订阅可用, 仅支持 {"role": "<角色>"}).
func whenOf(rule Rule) (func(contrib.AutomatorEvent) bool, error) {
	if !present(rule.When) {
		return nil, nil
	}
	if rule.On.Hook == "" {
		return nil, fmt.Errorf("when only goes with a hook subscription")
	}
	var filter struct {
		Role string `json:"role"`
	}
	dec := json.NewDecoder(bytes.NewReader(rule.When))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&filter); err != nil {
		return nil, fmt.Errorf(`when only supports {"role": "<role>"}: %v`, err)
	}
	if filter.Role == "" {
		return nil, nil
	}
	return func(ev contrib.AutomatorEvent) bool { return ev.Info().AgentType == filter.Role }, nil
}

func (p *Sidecar) toolCall(ctx context.Context, r *Registrar, name string, env contrib.ToolEnv, input json.RawMessage) contrib.ToolResult {
	return p.rpcCall(ctx, r, "tool.call", name, env, input)
}

func (p *Sidecar) rpcCall(ctx context.Context, r *Registrar, method, name string, env contrib.ToolEnv, input json.RawMessage) contrib.ToolResult {
	if !p.enabled.Load() {
		return contrib.ToolErrorf("plugin %s was unloaded", p.cfg.ID)
	}
	info, owner, err := envInfo(ctx, r, env)
	if err != nil {
		return contrib.ToolErrorf("%v", err)
	}
	params := map[string]any{"name": name, "input": input, "env": info}
	var out struct {
		Output  string `json:"output"`
		IsError bool   `json:"isError"`
		Attach  string `json:"attach"`
		Media   []struct {
			Path      string `json:"path"`
			MediaType string `json:"media_type"`
		} `json:"media"`
		Wake   string `json:"wake"`
		TeamID int64  `json:"team_id"`
	}
	if err := p.proc.call(ctx, method, params, toolScope(r, env, owner), &out); err != nil {
		return contrib.ToolErrorf("%v", err)
	}
	result := contrib.ToolResult{Output: out.Output, IsError: out.IsError, Attach: out.Attach}
	for _, m := range out.Media {
		result.Media = append(result.Media, contrib.ToolMedia{Path: m.Path, MediaType: m.MediaType})
	}
	if out.Wake != "" && env != nil {
		teamID := out.TeamID
		if teamID == 0 && owner != nil && owner.AutomatorID == r.AutomatorID(out.Wake) {
			teamID = owner.TeamID
		}
		if err := r.Wake(ctx, out.Wake, env.WorkspaceID(), teamID); err != nil {
			slog.Warn("plugin tool requested an automator wake", "plugin", p.cfg.ID, "tool", name, "automator", out.Wake, "err", err)
		}
	}
	return result
}

// envInfo 组装工具调用的会话, 工作空间与归属团队上下文.
func envInfo(ctx context.Context, r *Registrar, env contrib.ToolEnv) (map[string]any, *contrib.Owner, error) {
	if env == nil {
		return map[string]any{}, nil, nil
	}
	out := map[string]any{
		"session_id": env.SessionID(), "workspace_id": env.WorkspaceID(),
		"automator": nil, "team_id": nil, "team_template": nil, "label": nil,
	}
	if ws := env.Workspace(); ws != nil && ws.Root() != nil {
		out["cwd"] = ws.Root().Dir
	}
	owner, err := r.Owner(ctx, env.SessionID())
	if err != nil {
		return nil, nil, fmt.Errorf("look up the team that owns session #%d: %w", env.SessionID(), err)
	}
	if owner != nil {
		out["automator"], out["team_id"], out["team_template"], out["label"] = owner.AutomatorID, owner.TeamID, owner.Template, owner.Label
	}
	return out, owner, nil
}

// automatorCall 调插件 automator.invoke, 在取槽后再拍 Scope 快照以反映前序写调用状态.
func (p *Sidecar) automatorCall(ctx context.Context, r *Registrar, automatorID, rule string, s *contrib.AutomatorScope, ev contrib.AutomatorEvent) ([]contrib.Action, error) {
	if !p.enabled.Load() {
		// 返回 ErrUnloaded 使引擎重试时按当前配置取新进程规则
		return nil, fmt.Errorf("%w: %s", ErrUnloaded, p.cfg.ID)
	}
	payload := ev.Payload
	if !present(payload) {
		payload = json.RawMessage(`{}`)
	}
	tm := s.Team()
	build := func(c context.Context) (any, error) {
		sessions, err := s.Sessions(c)
		if err != nil {
			return nil, err
		}
		return map[string]any{
			"automator": automatorID, "rule": rule,
			"event": map[string]any{
				"id": ev.ID, "source": ev.Source, "kind": ev.Kind, "session_id": ev.SessionID, "payload": payload, "at": ev.At,
			},
			"team": map[string]any{
				"id":           tm.ID,
				"workspace_id": tm.WorkspaceID,
				"name":         tm.Name,
				"template":     tm.Template,
				"description":  tm.Description,
			},
			"sessions": sessions,
		}, nil
	}
	var out struct {
		Actions []contrib.Action `json:"actions"`
	}
	if err := p.proc.callWith(ctx, "automator.invoke", build, &callScope{r: r, workspaceID: tm.WorkspaceID, teamID: tm.ID, scope: s}, &out); err != nil {
		return nil, err
	}
	return out.Actions, nil
}

// hookCall 转发 hook.invoke, 能力作用域绑定会话所属团队的工作空间.
func (p *Sidecar) hookCall(ctx context.Context, r *Registrar, automatorID, name string, in contrib.HookInput) (contrib.HookOutput, error) {
	if !p.enabled.Load() {
		return contrib.HookOutput{}, nil
	}
	owner, err := r.opts.Host.Owner(ctx, in.SessionID)
	if err != nil {
		return contrib.HookOutput{}, err
	}
	var workspaceID, teamID int64
	if owner != nil {
		workspaceID, teamID = owner.WorkspaceID, owner.TeamID
	}
	var out contrib.HookOutput
	err = p.proc.call(ctx, "hook.invoke", map[string]any{"automator": automatorID, "team_id": teamID, "hook": name, "input": in}, &callScope{r: r, workspaceID: workspaceID, teamID: teamID}, &out)
	return out, err
}

// httpCall 转发 HTTP 请求至插件 http.handle (请求体上限 32 MB).
func (p *Sidecar) httpCall(w http.ResponseWriter, req *http.Request, r *Registrar, name string, names []string) {
	if !p.enabled.Load() {
		httpx.Fail(w, http.StatusNotFound, "plugin.gone", "the plugin was uninstalled", nil)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, 32<<20))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpx.Fail(w, http.StatusRequestEntityTooLarge, "request.tooLarge", fmt.Sprintf("the request body is over %d bytes", tooBig.Limit), map[string]any{"limit": tooBig.Limit})
			return
		}
		httpx.Fail(w, http.StatusBadRequest, "request.badBody", "the request body could not be read: "+err.Error(), nil)
		return
	}
	var out struct {
		Status int             `json:"status"`
		Body   json.RawMessage `json:"body"`
	}
	var bodyValue any
	if len(body) > 0 {
		if !json.Valid(body) {
			httpx.Fail(w, http.StatusBadRequest, "request.badBody", "the request body is not JSON", nil)
			return
		}
		bodyValue = json.RawMessage(body)
	}
	params := map[string]any{
		"route": name, "method": req.Method, "path": req.URL.Path,
		"path_values": pathValues(req, names), "query": req.URL.Query(), "body": bodyValue,
	}
	if l := contrib.RequestLocale(req); l != "" {
		params["locale"] = l
	}
	// 工作空间作用域严格由 workspaces/{id} 路径参数派生, 不存在时返回 404
	var workspaceID int64
	if v := req.PathValue("id"); v != "" {
		workspaceID, _ = strconv.ParseInt(v, 10, 64)
		exists := false
		if workspaceID > 0 {
			var err error
			if exists, err = r.opts.Host.WorkspaceExists(req.Context(), workspaceID); err != nil {
				httpx.Internal(w, err)
				return
			}
		}
		if !exists {
			httpx.Fail(w, http.StatusNotFound, "workspace.notFound", "workspace "+v+" does not exist", map[string]any{"id": v})
			return
		}
	}
	if err := p.proc.call(req.Context(), "http.handle", params, &callScope{r: r, workspaceID: workspaceID, canWake: true}, &out); err != nil {
		pluginErrors.Fail(w, err)
		return
	}
	status := out.Status
	if status == 0 {
		status = http.StatusOK
	}
	if status < 200 || status > 599 {
		httpx.Fail(w, http.StatusBadGateway, "plugin.badStatus", fmt.Sprintf("the plugin answered with HTTP status %d", status), map[string]any{"status": status})
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(out.Body)
}

func pathNames(path string) []string {
	var out []string
	for _, seg := range strings.Split(path, "/") {
		name, ok := strings.CutPrefix(seg, "{")
		if !ok {
			continue
		}
		if name, ok = strings.CutSuffix(name, "}"); !ok {
			continue
		}
		if name = strings.TrimSuffix(name, "..."); name != "" && name != "$" {
			out = append(out, name)
		}
	}
	return out
}

func pathValues(req *http.Request, names []string) map[string]string {
	out := make(map[string]string, len(names))
	for _, name := range names {
		out[name] = req.PathValue(name)
	}
	return out
}

var ErrUnloaded = errors.New("the plugin was unloaded")

// Drain 等待在途调用完成 (至多 drainWait) 并阻塞后续调用, 供重载切换前收口.
func (p *Sidecar) Drain() { p.proc.drain(drainWait) }

// Undrain 撤销收口 (重装配失败时恢复旧进程服务).
func (p *Sidecar) Undrain() { p.proc.undrain() }

func (p *Sidecar) State() (state string, err error, since time.Time) { return p.proc.state() }

// Close 收口并退出边车进程, 后续规则调用返回 ErrUnloaded.
func (p *Sidecar) Close() {
	p.proc.close()
	p.enabled.Store(false)
}

// discard 关闭未能接管的新实例, 并把 Skill 暂存换回上一份 (仍在运行的旧实例读取同一路径).
func (p *Sidecar) discard() {
	p.Close()
	if p.restore != nil {
		p.restore()
	}
}

// contractsOf 校验并合成 Role 的工具说明重写 (仅限本插件且在 Role 工具集内的工具).
func contractsOf(id string, tools []Tool, role Role) ([]contrib.ToolContract, error) {
	if len(role.ToolContracts) == 0 {
		return nil, nil
	}
	refs := contrib.ParseTools(role.ToolRefs).Tools
	pluginGroup := id + ".*"
	var out []contrib.ToolContract
	for _, c := range role.ToolContracts {
		i := slices.IndexFunc(tools, func(t Tool) bool { return contrib.PluginToolName(id, t.Name) == c.Name })
		if i < 0 {
			return nil, fmt.Errorf("%q is not a tool of this plugin: only this plugin's tools (%s) can be redescribed", c.Name, contrib.PluginToolName(id, "<tool>"))
		}
		if !slices.Contains(refs, c.Name) && !slices.Contains(refs, pluginGroup) {
			return nil, fmt.Errorf("tool %s is not in this role's tool set", c.Name)
		}
		contract := contrib.ToolContract{Name: c.Name, Description: c.Description}
		if len(c.Params) > 0 {
			schema, err := withParamDescriptions(tools[i].Schema, c.Params)
			if err != nil {
				return nil, fmt.Errorf("tool %s: %w", c.Name, err)
			}
			contract.Schema = schema
		}
		out = append(out, contract)
	}
	return out, nil
}

// withParamDescriptions 按 . 分隔路径 (遇 array 进 items) 重写 schema 参数说明, 路径缺失时报错.
func withParamDescriptions(raw json.RawMessage, params map[string]string) (json.RawMessage, error) {
	var schema map[string]any
	if present(raw) {
		if err := json.Unmarshal(raw, &schema); err != nil {
			return nil, err
		}
	}
	for _, path := range slices.Sorted(maps.Keys(params)) {
		node := schema
		for _, seg := range strings.Split(path, ".") {
			for node != nil && node["type"] == "array" {
				node, _ = node["items"].(map[string]any)
			}
			props, _ := node["properties"].(map[string]any)
			node, _ = props[seg].(map[string]any)
			if node == nil {
				return nil, fmt.Errorf("no parameter %s", path)
			}
		}
		node["description"] = params[path]
	}
	return json.Marshal(schema)
}
