package plugin

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// Assembler 是插件宿主驱动的下游模块 (Agent 模块): Reassemble 失败时保持现状.
type Assembler interface {
	Reassemble(ctx context.Context, src contrib.Source) error
	Close(ctx context.Context) error
}

type ManagerConfig struct {
	Launch *Launch
	// Builtins 为同进程原生 Go 插件, 固定排在边车插件之前且不可停用或卸载.
	Builtins []Plugin
	// InstallRoot 为上传插件的可写安装目录 (子目录名即插件 id), 为空时禁用上传安装.
	InstallRoot string
	// Mounted 为内置挂载插件目录, 仅支持停用, 同 id 时优先于安装目录.
	Mounted []string
	// SkillsRoot 为插件 Skill 暂存目录 (plugin-skills/); 为空时声明 skills 的插件加载失败.
	SkillsRoot string
}

// 单元自身状态; 运行期子进程状态见 process.state.
const (
	stateDisabled = "disabled"
	stateFailed   = "failed"
)

// unit 表示单个不可变插件单元, 变更时以新实例整项替换 (见 Manager.apply).
type unit struct {
	id  string
	dir string
	// 挂载插件仅支持停用, 脱离安装目录扫描增删
	mounted  bool
	disabled bool
	// 停用或加载失败时为 nil; 进程异常退出后保留实例直至手动重载, 保持会话不退役
	sidecar *Sidecar
	// 最近一次加载时的目录指纹, 供热重载判别变更
	print    string
	err      error
	failedAt time.Time
}

func (u *unit) state() (state string, err error, since time.Time) {
	switch {
	case u.disabled:
		return stateDisabled, nil, time.Time{}
	case u.sidecar == nil:
		return stateFailed, u.err, u.failedAt
	}
	return u.sidecar.State()
}

// Manager 管理插件单元表, 现行目录, 管理接口, 前端产物与热重载 (见 @docs/runtime/plugins.md).
// 装卸持 reloadMu 串行执行, 仅重载目标单元并原地重装配 Agent 模块; 边车进程退出记为 exited, 由人工手动重载.
type Manager struct {
	cfg       ManagerConfig
	assembler Assembler
	// catalog 为当前生效目录; startup 为启动期提交给 Agent 模块的来源
	catalog *Catalog
	startup *Source

	reloadMu sync.Mutex
	mu       sync.RWMutex
	// 按装配顺序排列: 挂载插件在前, 安装目录插件按目录名排序
	units  []*unit
	closed bool
	// 启动期读取失败或 id 冲突的挂载目录, 供 MountedFailures 汇报
	unreadable []error

	routes *http.ServeMux
}

// NewManager 创建空插件宿主; 启动顺序为 LoadAll -> Source -> Attach.
func NewManager(cfg ManagerConfig) *Manager {
	h := &Manager{cfg: cfg, routes: http.NewServeMux()}
	h.routes.HandleFunc("GET /plugins/installed", func(w http.ResponseWriter, r *http.Request) {
		h.listInstalled(w, contrib.RequestLocale(r))
	})
	// 从插件 web/dist 伺服前端产物; 开发态控制台经 HEAD 轮询产物变化.
	h.routes.HandleFunc("GET /plugins/{id}/assets/{file...}", func(w http.ResponseWriter, r *http.Request) {
		h.serveAsset(w, r, r.PathValue("id"), r.PathValue("file"))
	})
	h.routes.HandleFunc("POST /plugins/install", h.install)
	for _, action := range []string{"disable", "enable", "reload"} {
		h.routes.HandleFunc("POST /plugins/{id}/"+action, func(w http.ResponseWriter, r *http.Request) { h.lifecycle(w, r.PathValue("id"), action) })
	}
	h.routes.HandleFunc("DELETE /plugins/{id}", func(w http.ResponseWriter, r *http.Request) { h.uninstall(w, r.PathValue("id")) })
	return h
}

// LoadAll 启动时清理安装残留并加载挂载与安装目录插件; 同 id 保留先出现项, 单插件失败记为 failed (挂载插件经 MountedFailures 阻断启动).
func (h *Manager) LoadAll(ctx context.Context) {
	cleanInstallRoot(h.cfg.InstallRoot)
	var units []*unit
	var unreadable []error
	add := func(dir string, mounted bool) {
		skip := func(msg string, args ...any) {
			slog.Warn(msg, args...)
			if mounted {
				unreadable = append(unreadable, fmt.Errorf("%s: %s", dir, msg))
			}
		}
		dir, err := filepath.Abs(dir)
		if err != nil {
			skip("plugin directory skipped", "dir", dir, "err", err)
			return
		}
		cfg, err := ReadConfig(dir)
		if err != nil {
			skip("plugin directory skipped", "dir", dir, "err", err)
			return
		}
		if slices.ContainsFunc(units, func(u *unit) bool { return u.id == cfg.ID }) {
			skip("plugin skipped, another directory already has its id", "dir", dir, "plugin", cfg.ID)
			return
		}
		u := &unit{id: cfg.ID, dir: dir, mounted: mounted, print: fingerprint(dir)}
		if u.sidecar, u.err = h.load(ctx, dir); u.err != nil {
			u.failedAt = time.Now()
			slog.Warn("plugin failed to load, skipped", "dir", dir, "plugin", cfg.ID, "err", u.err)
		}
		units = append(units, u)
	}
	for _, dir := range h.cfg.Mounted {
		add(dir, true)
	}
	for _, name := range installedNames(h.cfg.InstallRoot) {
		add(filepath.Join(h.cfg.InstallRoot, name), false)
	}
	h.mu.Lock()
	h.units, h.unreadable = units, unreadable
	h.mu.Unlock()
}

// MountedFailures 汇总启动期未能启动的挂载插件错误; 内置插件为交付必需项, 非 nil 时进程退出.
func (h *Manager) MountedFailures() error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	errs := slices.Clone(h.unreadable)
	for _, u := range h.units {
		if u.mounted && !u.disabled && u.err != nil {
			errs = append(errs, fmt.Errorf("plugin %s: %w", u.id, u.err))
		}
	}
	return errors.Join(errs...)
}

// load 校验插件 id, 启动边车并暂存声明的 Skill; 暂存失败时关闭边车并返回错误.
func (h *Manager) load(ctx context.Context, dir string) (*Sidecar, error) {
	cfg, err := ReadConfig(dir)
	if err != nil {
		return nil, err
	}
	if !ValidID(cfg.ID) {
		return nil, fmt.Errorf("%s: invalid plugin id %q (a lowercase letter, then lowercase letters, digits and -)", dir, cfg.ID)
	}
	if slices.Contains(reservedIDs, cfg.ID) {
		return nil, fmt.Errorf("%s: plugin id %q is reserved (taken by the host's plugin management API: %s); use another id",
			dir, cfg.ID, strings.Join(reservedIDs, ", "))
	}
	p, err := Load(ctx, dir, h.cfg.Launch)
	if err != nil || p.cfg.Skills == "" {
		return p, err
	}
	if p.skills, p.restore, err = stageSkills(h.cfg.SkillsRoot, p.cfg.ID, p.dir, p.cfg.Skills); err != nil {
		p.Close()
		return nil, fmt.Errorf("plugin %s: stage its skills: %w", p.cfg.ID, err)
	}
	return p, nil
}

func live(units []*unit) []*Sidecar {
	var out []*Sidecar
	for _, u := range units {
		if u.sidecar != nil {
			out = append(out, u.sidecar)
		}
	}
	return out
}

// Source 返回启动期容错贡献来源, 装配失败的单个插件会被摘除并记录失败状态.
func (h *Manager) Source() *Source {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.startup = NewSource(h.plugins(live(h.units)), h.refresh)
	h.startup.drop = h.dropAtStartup
	return h.startup
}

func (h *Manager) plugins(sidecars []*Sidecar) []Plugin {
	out := make([]Plugin, 0, len(h.cfg.Builtins)+len(sidecars))
	out = append(out, h.cfg.Builtins...)
	for _, p := range sidecars {
		out = append(out, p)
	}
	return out
}

func (h *Manager) dropAtStartup(id string, err error) {
	h.mu.Lock()
	var sidecar *Sidecar
	if i := slices.IndexFunc(h.units, func(u *unit) bool { return u.id == id }); i >= 0 {
		u := *h.units[i]
		sidecar, u.sidecar, u.err, u.failedAt = u.sidecar, nil, err, time.Now()
		h.units = with(h.units, &u)
	}
	h.mu.Unlock()
	slog.Warn("plugin failed to assemble, skipped", "plugin", id, "err", err)
	if sidecar != nil {
		sidecar.Close()
	}
}

// Attach 绑定已装配的模块并接管启动目录, 须在 WatchInstalled 前调用.
func (h *Manager) Attach(a Assembler) {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	h.mu.Lock()
	h.assembler = a
	if h.startup != nil {
		h.catalog = h.startup.Catalog()
	}
	units := h.units
	h.mu.Unlock()
	h.pruneSkills(units)
}

func (h *Manager) unitOf(id string) *unit {
	for _, u := range h.snapshot() {
		if u.id == id {
			return u
		}
	}
	return nil
}

func (h *Manager) snapshot() []*unit {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.units
}

// with 替换或插入 u, 保持挂载插件在前, 安装插件按目录名排序.
func with(units []*unit, u *unit) []*unit {
	out := append(without(units, u.id), u)
	slices.SortStableFunc(out, func(a, b *unit) int {
		switch {
		case a.mounted && b.mounted:
			return 0
		case a.mounted:
			return -1
		case b.mounted:
			return 1
		}
		return strings.Compare(filepath.Base(a.dir), filepath.Base(b.dir))
	})
	return out
}

func without(units []*unit, id string) []*unit {
	return slices.DeleteFunc(slices.Clone(units), func(u *unit) bool { return u.id == id })
}

// refresh 在不重启边车的前提下重读清单并原地重装配; 失败时回滚清单. 调用方须释放该插件的调用槽位.
func (h *Manager) refresh(ctx context.Context, id string) error {
	// 独立超时, 与触发请求的取消解耦
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), opTimeout)
	defer cancel()
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	h.mu.RLock()
	units, assembler := h.units, h.assembler
	h.mu.RUnlock()
	if assembler == nil {
		return errors.New("the agent module is not ready yet")
	}
	i := slices.IndexFunc(units, func(u *unit) bool { return u.id == id && u.sidecar != nil })
	if i < 0 {
		return fmt.Errorf("plugin %s is not loaded", id)
	}
	src := NewSource(h.plugins(live(units)), h.refresh)
	if err := units[i].sidecar.Refresh(ctx, func() error { return assembler.Reassemble(ctx, src) }); err != nil {
		return err
	}
	if !h.commit(units, src.Catalog()) {
		return errClosing
	}
	return nil
}

// commit 在持 reloadMu 时切换单元表与目录并清理冗余 Skill 暂存; 宿主已关时返回 false.
func (h *Manager) commit(units []*unit, catalog *Catalog) bool {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return false
	}
	h.units, h.catalog = units, catalog
	h.mu.Unlock()
	h.pruneSkills(units)
	return true
}

var errClosing = errors.New("Ocellus is shutting down")

// apply 持 reloadMu 切换单元表; 存活边车集合变化时先收口待撤边车, 重装配成功后再关闭旧边车, 失败时回滚收口状态.
func (h *Manager) apply(ctx context.Context, next []*unit) error {
	h.mu.RLock()
	cur, assembler, closed := h.units, h.assembler, h.closed
	h.mu.RUnlock()
	if closed {
		return errClosing
	}
	was, now := live(cur), live(next)
	if slices.Equal(was, now) {
		h.mu.Lock()
		h.units = next
		h.mu.Unlock()
		return nil
	}
	if assembler == nil {
		return errors.New("the agent module is not ready yet")
	}
	var gone []*Sidecar
	for _, p := range was {
		if !slices.Contains(now, p) {
			gone = append(gone, p)
		}
	}
	for _, p := range gone {
		p.Drain()
	}
	src := NewSource(h.plugins(now), h.refresh)
	if err := assembler.Reassemble(ctx, src); err != nil {
		for _, p := range gone {
			p.Undrain()
		}
		return err
	}
	if !h.commit(next, src.Catalog()) {
		return errClosing
	}
	CloseAll(gone)
	return nil
}

// Handler 匹配插件管理接口路由 (/plugins/...); 未命中时由 ServeHTTP 转发给现行目录.
func (h *Manager) Handler(r *http.Request) (http.Handler, string) { return h.routes.Handler(r) }

// ServeHTTP 分发 /api/v1/plugins 请求: 优先匹配管理接口, 其余转发给现行插件目录.
func (h *Manager) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if _, pattern := h.Handler(r); pattern != "" {
		h.routes.ServeHTTP(w, r) // 经 mux 分发以填充路径参数
		return
	}
	h.mu.RLock()
	catalog, closed := h.catalog, h.closed
	h.mu.RUnlock()
	switch {
	case catalog == nil:
		http.NotFound(w, r)
	case closed:
		pluginErrors.Fail(w, errClosing)
	default:
		catalog.ServeHTTP(w, r)
	}
}

// Close 标记停机, 在 ctx 期限内等待在途装卸, 再关闭已绑定模块并并行关闭全部边车.
func (h *Manager) Close(ctx context.Context) {
	h.mu.Lock()
	h.closed = true
	h.mu.Unlock()
	if h.lockReload(ctx) {
		defer h.reloadMu.Unlock()
	} else {
		slog.Warn("a plugin operation is still running at shutdown, closing the plugins without waiting for it")
	}
	h.mu.RLock()
	units, assembler := h.units, h.assembler
	h.mu.RUnlock()
	if assembler != nil {
		if err := assembler.Close(ctx); err != nil {
			slog.Warn("close the agent module", "err", err)
		}
	}
	CloseAll(live(units))
}

func (h *Manager) lockReload(ctx context.Context) bool {
	for !h.reloadMu.TryLock() {
		select {
		case <-time.After(2 * time.Millisecond):
		case <-ctx.Done():
			return false
		}
	}
	return true
}

const opTimeout = 2 * time.Minute

// pluginErrors 映射停机 503; 插件显式错误 (CallError) 与无响应 (NoAnswer) 由其自带状态码处理.
var pluginErrors = httpx.Errors{{Err: errClosing, Status: http.StatusServiceUnavailable, Key: "server.closing"}}

func notInstalled(w http.ResponseWriter, id string) {
	httpx.Fail(w, http.StatusNotFound, "plugin.notFound", "no such plugin: "+id, map[string]any{"id": id})
}

func loadFailed(w http.ResponseWriter, err error) {
	httpx.Fail(w, http.StatusBadRequest, "plugin.loadFailed", "the plugin could not be loaded: "+err.Error(), map[string]any{"error": err.Error()})
}

// lifecycle 执行单插件 disable/enable/reload: disable 退役相关会话, enable/reload 重载目录并原地重装配 (失败保留既有边车).
func (h *Manager) lifecycle(w http.ResponseWriter, id, action string) {
	h.reloadMu.Lock()
	defer h.reloadMu.Unlock()
	if h.closedErr() != nil {
		pluginErrors.Fail(w, errClosing)
		return
	}
	u := h.unitOf(id)
	if u == nil {
		notInstalled(w, id)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), opTimeout)
	defer cancel()
	next := *u
	switch {
	case action == "disable":
		next.disabled, next.sidecar, next.err = true, nil, nil
	case action == "reload" && u.disabled:
		httpx.Fail(w, http.StatusConflict, "plugin.disabled", "plugin "+id+" is disabled; enabling it loads it again", map[string]any{"id": id})
		return
	case action == "enable" && !u.disabled && u.sidecar != nil:
	default:
		next.print = fingerprint(u.dir)
		p, err := h.load(ctx, u.dir)
		if err != nil {
			if !u.disabled && u.sidecar == nil {
				failed := *u
				failed.print, failed.err, failed.failedAt = next.print, err, time.Now()
				_ = h.apply(ctx, with(h.snapshot(), &failed))
			}
			loadFailed(w, err)
			return
		}
		next.disabled, next.sidecar, next.err = false, p, nil
	}
	if err := h.apply(ctx, with(h.snapshot(), &next)); err != nil {
		if next.sidecar != nil && next.sidecar != u.sidecar {
			next.sidecar.discard()
		}
		pluginErrors.Fail(w, err)
		return
	}
	state, _, _ := next.state()
	httpx.OK(w, map[string]any{"plugin": id, "action": action, "state": state})
}

func (h *Manager) closedErr() error {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.closed {
		return errClosing
	}
	return nil
}

type installedPlugin struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Description string `json:"description,omitempty"`
	Dir         string `json:"dir"`
	// 仅安装目录下的插件可卸载
	Removable bool `json:"removable"`
	// running, disabled, failed, exited 或 stuck; 后三者附带 Error 与 Since
	State string     `json:"state"`
	Error string     `json:"error,omitempty"`
	Since *time.Time `json:"since,omitempty"`
}

func (h *Manager) listInstalled(w http.ResponseWriter, lang string) {
	units := h.snapshot()
	out := make([]installedPlugin, 0, len(units))
	for _, u := range units {
		item := installedPlugin{ID: u.id, Dir: u.dir, Removable: !u.mounted}
		if cfg, err := ReadConfig(u.dir); err == nil {
			item.Name, item.Version, item.Description = cfg.Name, cfg.Version, cfg.Description.In(lang)
		}
		state, err, since := u.state()
		item.State = state
		if err != nil {
			item.Error = err.Error()
		}
		if !since.IsZero() {
			item.Since = &since
		}
		out = append(out, item)
	}
	slices.SortFunc(out, func(a, b installedPlugin) int { return strings.Compare(a.ID, b.ID) })
	httpx.OK(w, out)
}

// serveAsset 伺服插件 web/dist 下的前端产物, 经 os.Root 限定在该目录内 (含符号链接解析), 防目录穿越.
func (h *Manager) serveAsset(w http.ResponseWriter, r *http.Request, id, rest string) {
	u := h.unitOf(id)
	if u == nil || !fs.ValidPath(rest) || rest == "." {
		http.NotFound(w, r)
		return
	}
	root, err := os.OpenRoot(filepath.Join(u.dir, "web", "dist"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	// URL 固定而产物随 reload 变化, 强制浏览器带条件请求校验
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeFileFS(w, r, root.FS(), rest)
}

// installedNames 返回安装目录下含 plugin.json 且非点开头的子目录名.
func installedNames(root string) []string {
	if root == "" {
		return nil
	}
	ents, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("read the plugin install directory", "dir", root, "err", err)
		}
		return nil
	}
	var out []string
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, e.Name(), "plugin.json")); err != nil {
			continue
		}
		out = append(out, e.Name())
	}
	return out
}
