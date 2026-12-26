// Package workspace 管理工作空间目录，执行环境缓存，沙箱环境变量与执行环境覆盖。
package workspace

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// BridgeProvider 将宿主统一网桥注入工作空间（容器侧经 bridge-relay，宿主机 WebFetch 经 DialContext）。
type BridgeProvider struct {
	ServeConn   func(ctx context.Context, workspaceID int64, conn net.Conn)
	Policy      func(ctx context.Context, workspaceID int64) (sandbox.BridgePolicy, error)
	DialContext func(ctx context.Context, workspaceID int64, network, addr string) (net.Conn, error)
}

// Provider 按工作空间缓存目录句柄与沙箱实例（满足 harness.Workspaces），沙箱按需拉起并在闲置后停止。
type Provider struct {
	Root    string // 工作空间数据根目录（workspaces/）
	Network bool
	Bridge  *BridgeProvider
	// Sandbox 读取工作空间当前执行模式，镜像与 socket；workspaceID<=0 返回全局配置（闲置清理用）。
	Sandbox   func(workspaceID int64) (mode sandbox.Mode, image, socket string)
	Overrides EnvironmentOverrides
	Env       SandboxEnv
	External  ExternalDirs
	ReadOnly  []string // 只读原位挂载进沙箱容器的宿主机目录（全局与插件 Skill）
	// Seed 在工作空间数据目录首次创建时调用；调用方可能持锁或处于插件回调中，禁止同步等待 Provider 或插件。
	Seed    func(workspaceID int64, dir string)
	Changed func(workspaceID int64) // 文件写入或命令结束/静默时通知变更流与 git 状态缓存

	mu      sync.Mutex
	cache   map[int64]*handle
	boxes   map[int64]*sandbox.Box // 与闲置检查共享沙箱实例
	opening map[int64]*opening     // 同工作空间并发 Open 去重
	rebuilt map[int64]int          // 重建代数，防止并发 Rebuild 期间的旧 Open 写入缓存
}

type handle struct {
	workspaceID int64
	bridge      *BridgeProvider
	root        *fsx.Root
	ocellus     *fsx.Root
	box         *sandbox.Box
	files       fsx.FS
	ocellusDir  string // 未解引用的数据目录路径，与沙箱挂载路径一致
}

func (w *handle) Root() *fsx.Root    { return w.root }
func (w *handle) Ocellus() *fsx.Root { return w.ocellus }
func (w *handle) Box() *sandbox.Box  { return w.box }
func (w *handle) Files() fsx.FS      { return w.files }

func (w *handle) OcellusPath(rel string) string {
	return sessionPath(w.box.Docker(), w.ocellusDir, rel)
}
func (w *handle) Fetch(ctx context.Context, url string) (*web.Page, error) {
	if !w.box.Docker() && w.bridge != nil && w.bridge.DialContext != nil && w.bridge.Policy != nil {
		pol, err := w.bridge.Policy(ctx, w.workspaceID)
		if err != nil {
			return nil, fmt.Errorf("read the workspace egress policy: %w", err)
		}
		if pol.HasDefault {
			return web.GetWithDial(ctx, url, func(dctx context.Context, network, addr string) (net.Conn, error) {
				return w.bridge.DialContext(dctx, w.workspaceID, network, addr)
			})
		}
	}
	return fetch(ctx, w.box, url)
}

func (p *Provider) Dir(workspaceID int64) string {
	if dir, ok := p.External.Get(workspaceID); ok {
		return dir
	}
	return p.ManagedDir(workspaceID)
}

func (p *Provider) Paths(workspaceID int64) []string {
	if paths := p.External.Paths(workspaceID); len(paths) > 0 {
		return paths
	}
	return []string{p.ManagedDir(workspaceID)}
}

func (p *Provider) OcellusDir(workspaceID int64) string {
	return filepath.Join(p.Root, fmt.Sprintf("%d", workspaceID))
}

// OcellusPath 计算工作空间数据目录相对路径在会话侧的绝对路径（不打开工作空间也不建目录）。
func (p *Provider) OcellusPath(workspaceID int64, rel string) string {
	return sessionPath(p.UsesSandbox(workspaceID), p.OcellusDir(workspaceID), rel)
}

func (p *Provider) ManagedDir(workspaceID int64) string {
	return filepath.Join(p.OcellusDir(workspaceID), layout.Files)
}

// IDs 返回 Root 下正整数命名的工作空间目录 ID。
func (p *Provider) IDs() ([]int64, error) {
	entries, err := os.ReadDir(p.Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if id, err := strconv.ParseInt(e.Name(), 10, 64); err == nil && id > 0 && strconv.FormatInt(id, 10) == e.Name() {
			out = append(out, id)
		}
	}
	return out, nil
}

// EnsureDir 初始化工作空间数据目录并在首次创建时触发 Seed（不启动沙箱）。
func (p *Provider) EnsureDir(workspaceID int64) error {
	_, err := p.ensureDir(workspaceID)
	return err
}

// ensureDir 初始化工作空间数据目录与检查点目录（供沙箱只读挂载），自选工作目录缺失时报错。
func (p *Provider) ensureDir(workspaceID int64) (string, error) {
	ocellusDir, dir := p.OcellusDir(workspaceID), p.Dir(workspaceID)
	_, external := p.External.Get(workspaceID)
	fresh, err := layout.EnsureLayout(ocellusDir, !external)
	if err != nil {
		return "", fmt.Errorf("initialize the directory of workspace %d at %s: %w", workspaceID, ocellusDir, err)
	}
	if err := os.MkdirAll(filepath.Join(ocellusDir, layout.Checkpoints), 0o755); err != nil {
		return "", fmt.Errorf("initialize the directory of workspace %d at %s: %w", workspaceID, ocellusDir, err)
	}
	if external {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return "", fmt.Errorf("the working directory of workspace %d is not a usable directory: %s", workspaceID, dir)
		}
	}
	if fresh && p.Seed != nil {
		p.Seed(workspaceID, ocellusDir)
	}
	return dir, nil
}

func (p *Provider) sandboxCfg(workspaceID int64) (sandbox.Mode, string, string) {
	if p.Sandbox == nil {
		return "", "", ""
	}
	return p.Sandbox(workspaceID)
}

func (p *Provider) UsesSandbox(workspaceID int64) bool {
	mode, _, _ := p.sandboxCfg(workspaceID)
	return mode == sandbox.ModeDocker
}

// instance 基于 Root 短哈希生成实例标识，隔离共用同一 Docker 的多 Ocellus 容器。
func (p *Provider) instance() string {
	sum := sha256.Sum256([]byte(p.Root))
	return hex.EncodeToString(sum[:4])
}

// box 持 p.mu 懒构造沙箱句柄（不拉起容器，供清理与回收复用）。
func (p *Provider) box(workspaceID int64) (*sandbox.Box, error) {
	if b, ok := p.boxes[workspaceID]; ok {
		return b, nil
	}
	mode, image, socket := p.sandboxCfg(workspaceID)
	paths := p.Paths(workspaceID)
	var bridgeHooks *sandbox.BridgeHooks
	if p.Bridge != nil {
		bp := p.Bridge
		wsID := workspaceID
		bridgeHooks = &sandbox.BridgeHooks{}
		if bp.ServeConn != nil {
			bridgeHooks.ServeConn = func(ctx context.Context, conn net.Conn) {
				bp.ServeConn(ctx, wsID, conn)
			}
		}
		if bp.Policy != nil {
			bridgeHooks.Policy = func(ctx context.Context) (sandbox.BridgePolicy, error) {
				return bp.Policy(ctx, wsID)
			}
		}
	}
	b, err := sandbox.New(sandbox.Config{
		Mode: mode, Dir: paths[0], ExtraDirs: paths[1:], OcellusDir: p.OcellusDir(workspaceID), ReadOnlyDirs: p.ReadOnly,
		Name: fmt.Sprintf("ocellus-%s-workspace-%d", p.instance(), workspaceID), WorkspaceID: workspaceID, Instance: p.instance(),
		Image: image, Network: p.Network, DockerSocket: socket,
		Env:     func() []string { return p.Env.Vars(workspaceID) },
		Bridge:  bridgeHooks,
		Changed: func() { p.FilesChanged(workspaceID) },
	})
	if err != nil {
		return nil, err
	}
	if p.boxes == nil {
		p.boxes = map[int64]*sandbox.Box{}
	}
	p.boxes[workspaceID] = b
	return b, nil
}

// Environment 生成会话上下文的执行环境说明（仅列环境变量名以保护凭据值）。
func (p *Provider) Environment(workspaceID int64) string {
	mode, image, _ := p.sandboxCfg(workspaceID)
	lines := environmentLines(mode, image, p.Paths(workspaceID), p.OcellusDir(workspaceID))
	if names := p.Env.Names(workspaceID); len(names) > 0 {
		lines = append(lines, "env: "+strings.Join(names, ", ")+" (every command carries these environment variables configured by the deployment; the values are not here; see the matching skill in the available-skills list for how to use them)")
	}
	return strings.Join(lines, "\n")
}

// WorkspaceNote 拼接项目 AGENTS.md 与工作空间须知作为会话上下文正文；外部目录沿用 Claude Code 语义自 Git 根逐层读取，
// 托管目录只读其自身（运行时目录可能位于宿主仓库之内，不得带入宿主仓库的 AGENTS.md）。
func (p *Provider) WorkspaceNote(workspaceID int64) string {
	paths, bounded := p.External.Paths(workspaceID), false
	if len(paths) == 0 {
		paths, bounded = []string{p.ManagedDir(workspaceID)}, true
	}
	return strings.TrimSpace(projectInstructions(paths, bounded) + "\n\n" + p.Overrides.Note(workspaceID))
}

func hostOS() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return runtime.GOOS
}

func environmentLines(mode sandbox.Mode, image string, paths []string, ocellus string) []string {
	osLine := fmt.Sprintf("os: %s (%s); you run in a local process on the host, and the bash tool runs host commands directly", hostOS(), runtime.GOARCH)
	access := "bash can access the listed paths"
	ocellusLine := fmt.Sprintf("ocellus directory: %q (this workspace's memory, skills, attachments and command outputs; Ocellus gives you the paths inside it)", ocellus)
	if mode == sandbox.ModeDocker {
		osLine = fmt.Sprintf("os: Linux sandbox (image %s); bash runs in this container, where the workspace paths have the same path as on the host; the container stops when idle and starts again on the next command, keeping files and installed packages but not running processes", image)
		access = "file tools and bash can access only the listed paths and the ocellus directory, and Read, Glob and Grep can also read a skill's base directory"
		for i := range paths {
			paths[i] = sandbox.WorkspaceMountPath(paths[i])
		}
		ocellusLine = fmt.Sprintf("ocellus directory: %q, also at %s (this workspace's memory, skills, attachments and command outputs; Ocellus gives you the paths inside it)", sandbox.WorkspaceMountPath(ocellus), layout.ContainerDir)
	}
	encoded, _ := json.Marshal(paths)
	return []string{
		osLine,
		fmt.Sprintf("cwd: %q", paths[0]),
		"workspace paths: " + string(encoded) + " (file tools are rooted at cwd; " + access + "; this workspace is shared with others)",
		ocellusLine,
	}
}

func sessionPath(docker bool, ocellus, rel string) string {
	host := filepath.Join(ocellus, filepath.FromSlash(rel))
	if docker {
		return sandbox.WorkspaceMountPath(host)
	}
	return host
}

type opening struct {
	done chan struct{}
	w    *handle
	err  error
}

var ensureLimit = 15 * time.Minute

// ensureBox 为测试可替换的沙箱准备入口。
var ensureBox = func(ctx context.Context, _ int64, b *sandbox.Box) error { return b.Ensure(ctx) }

// Open 并发去重打开工作空间与沙箱（在锁外准备沙箱，独立于首个调用方取消，超时 ensureLimit）。
func (p *Provider) Open(ctx context.Context, workspaceID int64) (Workspace, error) {
	p.mu.Lock()
	if w, ok := p.cache[workspaceID]; ok {
		p.mu.Unlock()
		return w, nil
	}
	op := p.opening[workspaceID]
	if op == nil {
		op = &opening{done: make(chan struct{})}
		if p.opening == nil {
			p.opening = map[int64]*opening{}
		}
		p.opening[workspaceID] = op
		box, err := p.box(workspaceID)
		go p.open(context.WithoutCancel(ctx), workspaceID, op, box, err, p.rebuilt[workspaceID])
	}
	p.mu.Unlock()
	select {
	case <-op.done:
		if op.err != nil {
			return nil, op.err
		}
		return op.w, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (p *Provider) open(ctx context.Context, workspaceID int64, op *opening, box *sandbox.Box, boxErr error, rebuilt int) {
	w, err := func() (*handle, error) {
		if boxErr != nil {
			return nil, boxErr
		}
		dir, err := p.ensureDir(workspaceID)
		if err != nil {
			return nil, err
		}
		root, err := fsx.New(dir)
		if err != nil {
			return nil, err
		}
		ocellus, err := fsx.New(p.OcellusDir(workspaceID))
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(ctx, ensureLimit)
		defer cancel()
		if err := ensureBox(ctx, workspaceID, box); err != nil {
			return nil, err
		}
		return &handle{workspaceID: workspaceID, bridge: p.Bridge, root: root, ocellus: ocellus, box: box, files: p.reporting(workspaceID, files(root, box)), ocellusDir: p.OcellusDir(workspaceID)}, nil
	}()
	p.mu.Lock()
	delete(p.opening, workspaceID)
	if err == nil && p.rebuilt[workspaceID] == rebuilt {
		if p.cache == nil {
			p.cache = map[int64]*handle{}
		}
		p.cache[workspaceID] = w
	}
	p.mu.Unlock()
	op.w, op.err = w, err
	close(op.done)
}

// Files 返回控制台文件区使用的 fsx.FS；create 为假且目录缺失时返回不存在错误，为真时按需初始化。
func (p *Provider) Files(_ context.Context, workspaceID int64, create bool) (fsx.FS, error) {
	dir := p.Dir(workspaceID)
	if create {
		var err error
		if dir, err = p.ensureDir(workspaceID); err != nil {
			return nil, err
		}
	}
	root, err := fsx.New(dir)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	box, err := p.box(workspaceID)
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return p.reporting(workspaceID, files(root, box)), nil
}

// FilesChanged 通知变更流与 git 缓存（用于检查点还原，git 写操作等绕过 fsx 的改动）。
func (p *Provider) FilesChanged(workspaceID int64) {
	if p.Changed != nil {
		p.Changed(workspaceID)
	}
}

func (p *Provider) reporting(workspaceID int64, fs fsx.FS) fsx.FS {
	if fs == nil || p.Changed == nil {
		return fs
	}
	return reportingFS{FS: fs, changed: func() { p.Changed(workspaceID) }}
}

func (p *Provider) OcellusRoot(_ context.Context, workspaceID int64, create bool) (*fsx.Root, error) {
	if create {
		if _, err := p.ensureDir(workspaceID); err != nil {
			return nil, err
		}
	}
	return fsx.New(p.OcellusDir(workspaceID))
}

// Box 返回工作空间执行环境句柄（仅构造不拉起容器）。
func (p *Provider) Box(workspaceID int64) (*sandbox.Box, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.box(workspaceID)
}

// Reap 回收沙箱内携带 mark 的进程（仅构造句柄不拉起容器）。
func (p *Provider) Reap(ctx context.Context, workspaceID int64, mark string) error {
	p.mu.Lock()
	box, err := p.box(workspaceID)
	p.mu.Unlock()
	if err != nil {
		return err
	}
	return box.Reap(ctx, mark)
}

// Remove 销毁沙箱容器并将工作空间数据目录（Root/<id>）交给 discard，保留用户自选工作目录。
func (p *Provider) Remove(ctx context.Context, workspaceID int64, discard func(path string) error) error {
	firstErr := p.Rebuild(ctx, workspaceID)
	if err := discard(p.OcellusDir(workspaceID)); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// Rebuild 清除缓存并销毁沙箱容器（保留工作空间文件，不预先拉起容器），下次使用时按最新配置重建。
func (p *Provider) Rebuild(ctx context.Context, workspaceID int64) error {
	p.mu.Lock()
	box, firstErr := p.box(workspaceID)
	p.forget(workspaceID)
	p.mu.Unlock()
	if err := box.Remove(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	return firstErr
}

// forget 清除工作空间的缓存并作废进行中的 Open，下次使用时按最新配置构造；调用方持 p.mu。
func (p *Provider) forget(workspaceID int64) {
	delete(p.cache, workspaceID)
	delete(p.boxes, workspaceID)
	if p.rebuilt == nil {
		p.rebuilt = map[int64]int{}
	}
	p.rebuilt[workspaceID]++
}

// retireLimit 限定设置改动后等待旧沙箱退场的时间，Docker 无响应时不拖住保存。
const retireLimit = 30 * time.Second

// SandboxChanged 在执行模式、镜像或 socket 的设置保存后调用：生效值已变的工作空间从下一条命令起按新值执行，旧沙箱退场（见 Box.Retire）。
func (p *Provider) SandboxChanged(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), retireLimit)
	defer cancel()
	var wg sync.WaitGroup
	defer wg.Wait()
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, box := range p.boxes {
		mode, image, socket := p.sandboxCfg(id)
		if box.Uses(mode, image, socket) {
			continue
		}
		p.forget(id)
		wg.Go(func() {
			if err := box.Retire(ctx, mode, socket); err != nil {
				slog.Warn("sandbox settings changed; tear down the old sandbox", "workspace", id, "err", err)
			}
		})
	}
}

const idleCheckEvery = time.Minute

// Patrol 按动态间隔巡检本实例运行中的沙箱容器（按标签覆盖所有工作空间），停止出口策略不再允许直连的与闲置的；
// idle 为 0 时只查前者。无法列容器时仅首次记日志。
func (p *Provider) Patrol(ctx context.Context, idle func() time.Duration) {
	failing := false
	for {
		wait := idleCheckEvery
		if d := idle(); d > 0 {
			wait = max(time.Second, min(idleCheckEvery, d/2))
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		err := p.patrolOnce(ctx, idle())
		if err != nil && !failing {
			slog.Warn("sandbox patrol: list running sandboxes", "err", err)
		}
		failing = err != nil
	}
}

func (p *Provider) patrolOnce(ctx context.Context, idle time.Duration) error {
	return p.eachRunning(ctx, func(id int64, box *sandbox.Box, err error) {
		if err != nil {
			slog.Warn("sandbox patrol: inspect the workspace sandbox", "workspace", id, "err", err)
			return
		}
		stopped, err := stopOutsideTun(ctx, id, box)
		if err != nil {
			slog.Warn("sandbox patrol: check the workspace sandbox against the egress policy", "workspace", id, "err", err)
		}
		if stopped || idle <= 0 {
			return
		}
		stopped, err = box.StopWhenIdle(ctx, idle)
		if err != nil {
			slog.Warn("sandbox patrol: stop the idle workspace sandbox", "workspace", id, "err", err)
		} else if stopped {
			slog.Info("idle sandbox stopped, started again on the next command", "workspace", id, "idle", idle)
		}
	})
}

// StopOutsideTun 立即停止出口策略要求 TUN 模式而仍能直连的沙箱容器，单个失败不影响其余；漏掉的由 Patrol 补停。
func (p *Provider) StopOutsideTun(ctx context.Context) error {
	var errs []error
	err := p.eachRunning(ctx, func(id int64, box *sandbox.Box, err error) {
		if err == nil {
			_, err = stopOutsideTun(ctx, id, box)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("stop the sandbox of workspace %d: %w", id, err))
		}
	})
	return errors.Join(append(errs, err)...)
}

func stopOutsideTun(ctx context.Context, id int64, box *sandbox.Box) (bool, error) {
	stopped, err := box.StopOutsideTun(ctx)
	if stopped {
		slog.Info("sandbox outside the TUN bridge stopped, rebuilt on the next command", "workspace", id)
	}
	return stopped, err
}

// eachRunning 对本实例每个运行中的工作空间容器调用一次 do（按标签列出，含本进程尚未打开的工作空间）。
func (p *Provider) eachRunning(ctx context.Context, do func(id int64, box *sandbox.Box, err error)) error {
	_, _, socket := p.sandboxCfg(0)
	ids, err := sandbox.RunningWorkspaces(ctx, socket, p.instance())
	if err != nil {
		return err
	}
	for _, id := range ids {
		box, err := p.Box(id)
		do(id, box, err)
	}
	return nil
}
