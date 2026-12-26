// Package sandbox 管理工作空间执行环境：docker 模式维护独立常驻容器（目录原位挂载、闲置自动停止），local 模式在宿主机执行。
package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"

	"github.com/ccobcode/ocellus/runtime/dockersock"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/procenv"
)

type Mode string

const (
	ModeDocker Mode = "docker"
	ModeLocal  Mode = "local"
)

type Config struct {
	Mode         Mode
	Dir          string   // 默认工作目录
	ExtraDirs    []string // 附加工作目录
	OcellusDir   string   // 工作空间数据目录，原位及 /root/.ocellus 挂载，检查点只读
	ReadOnlyDirs []string // 只读原位挂载的宿主机目录（如 Skill 目录），缺失项跳过
	Name         string   // 容器名
	WorkspaceID  int64
	Instance     string // 区分共享 Docker 的多实例标签
	Image        string
	Network      bool
	DockerSocket string
	Env          func() []string // 每条命令执行前动态求值的附加环境变量
	Bridge       *BridgeHooks    // 可选宿主统一网桥中继（127.0.0.1:1080）；TUN 模式下容器只有通向它的 TUN 网卡
	tun          bool            // 由 ensureContainer 按现行策略填入
	Changed      func()          // 命令结束或输出静默 Quiet 后触发文件变更通知（Exec 不触发）
}

const dockerShell = "bash"

const Quiet = time.Second

type Exec struct {
	Command string
	// Marks 注入进程环境的回收标记（子孙进程继承），首个标记用于取消回收。
	Marks []string
	// Out 接收合流的 stdout 与 stderr，不可为 nil。
	Out io.Writer
}

// Result 为命令结果；未取得退出码时 ExitCode 为 -1 且 Err 非空。
type Result struct {
	ExitCode int
	Err      error
}

type Box struct {
	cfg    Config
	api    *dockerAPI
	settle settle
	// 命令与终端持读锁，StopWhenIdle 抢写锁确保无活动再停容器
	gate sync.RWMutex
	last atomic.Int64
	// run 为已按现行策略核对的容器运行实例（ID@StartedAt）；helperRun 与 networkRun 记录已装入辅助程序与已配置网络的运行实例（容器重启后均须重做）；install 串行化初始化
	run        atomic.Value
	helperRun  atomic.Value
	networkRun atomic.Value
	install    sync.Mutex
	// relayMu 覆盖中继检查到启动的全过程，容器回环 1080 只容一个中继
	relayMu sync.Mutex
	relay   *activeRelay
}

// Uses 报告 b 是否按给定的执行模式、镜像与 Docker socket 构造；主机模式不看镜像与 socket。
func (b *Box) Uses(mode Mode, image, socket string) bool {
	if b == nil {
		return mode == ""
	}
	return b.cfg.Mode == mode && (mode != ModeDocker || b.cfg.Image == image && b.cfg.DockerSocket == socket)
}

// Retire 在设置改用 mode 与 socket 后让 b 退场：仍在同一 Docker 上时只停中继（容器回环 1080 只容一个），同名容器由后继的 Box 按漂移重建；
// 否则容器无人再用，直接删除。主机模式下已在运行的命令不受影响。
func (b *Box) Retire(ctx context.Context, mode Mode, socket string) error {
	if !b.Docker() {
		return nil
	}
	if mode == ModeDocker && b.cfg.DockerSocket == socket {
		b.stopRelay()
		return nil
	}
	return b.Remove(ctx)
}

func (b *Box) Remove(ctx context.Context) error {
	if b == nil || b.cfg.Mode != ModeDocker || b.api == nil {
		return nil
	}
	b.stopRelay()
	return b.api.remove(ctx, b.cfg.Name)
}

// New 按 cfg 构造执行环境（Mode 为 docker 或 local，空串返回 nil）。
func New(cfg Config) (*Box, error) {
	switch cfg.Mode {
	case "":
		return nil, nil
	case ModeDocker, ModeLocal:
	default:
		return nil, fmt.Errorf("sandbox: unsupported execution mode %q (only %s or %s)", cfg.Mode, ModeDocker, ModeLocal)
	}
	if strings.TrimSpace(cfg.Dir) == "" {
		return nil, fmt.Errorf("sandbox: workspace dir is required")
	}
	if abs, err := filepath.Abs(cfg.Dir); err == nil {
		cfg.Dir = abs
	}
	b := &Box{cfg: cfg}
	b.settle.fn = cfg.Changed
	b.touch()
	if cfg.Mode == ModeDocker {
		api, err := newDockerAPI(cfg.DockerSocket)
		if err != nil {
			return nil, err
		}
		b.api = api
	}
	return b, nil
}

// Ensure 确保沙箱容器运行：联网容器每次启动后先由宿主配置网络再放行命令（TUN 模式建立 TUN 网卡，否则阻断宿主机路由；失败则拒绝执行），
// 并按需启动 bridge-relay。
func (b *Box) Ensure(ctx context.Context) error {
	if b == nil || b.cfg.Mode != ModeDocker {
		return nil
	}
	var pol BridgePolicy
	var run string
	// 新启动的容器按现行策略再核对一遍：策略在启动期间变更时，StopOutsideTun 看不到还没运行的容器。
	// 核对过才写入 b.run，并发的 Ensure 不会把未核对的实例当作已核对
	for {
		started := run
		var err error
		if pol, err = b.bridgePolicy(ctx); err != nil {
			return err
		}
		if run, err = b.ensureContainer(ctx, pol.Tun); err != nil {
			return err
		}
		if run == started || b.run.Load() == run {
			break
		}
	}
	b.run.Store(run)
	if err := b.ensureNetwork(ctx, run, pol.Tun); err != nil {
		return err
	}
	return b.ensureBridgeRelay(ctx, run)
}

func (b *Box) ensureNetwork(ctx context.Context, run string, tun bool) error {
	if !b.cfg.Network || b.networkRun.Load() == run {
		return nil
	}
	b.install.Lock()
	defer b.install.Unlock()
	if b.networkRun.Load() == run {
		return nil
	}
	setup := b.block
	if tun {
		setup = b.tunSetup
	}
	if err := setup(ctx, run); err != nil {
		return err
	}
	b.networkRun.Store(run)
	return nil
}

// ensureContainer 确保容器配置匹配并运行，返回本次运行标识（ID@StartedAt）。
func (b *Box) ensureContainer(ctx context.Context, tun bool) (run string, err error) {
	cfg := b.cfg
	if tun {
		cfg.tun, cfg.Network = cfg.Network, false
	}
	imageID, err := b.api.ensureImage(ctx, cfg.Image)
	if err != nil {
		return "", err
	}
	info, err := b.api.inspect(ctx, cfg.Name)
	if err == nil {
		if !containerMatches(info, cfg, imageID) {
			b.stopRelay()
			if err := b.api.remove(ctx, cfg.Name); err != nil {
				return "", err
			}
		} else {
			if info.State.Running {
				return runOf(info), nil
			}
			return b.started(ctx, b.api.start(ctx, cfg.Name))
		}
	}
	if err != nil && !cerrdefs.IsNotFound(err) {
		return "", err
	}
	if err := b.api.create(ctx, cfg); err != nil {
		if cerrdefs.IsConflict(err) {
			return b.started(ctx, b.api.start(ctx, cfg.Name))
		}
		return "", explainMount(err)
	}
	return b.started(ctx, b.api.start(ctx, cfg.Name))
}

func (b *Box) started(ctx context.Context, err error) (string, error) {
	if err != nil {
		return "", explainMount(err)
	}
	info, err := b.api.inspect(ctx, b.cfg.Name)
	if err != nil {
		return "", err
	}
	return runOf(info), nil
}

func runOf(info *container.InspectResponse) string {
	if info.State == nil {
		return info.ID
	}
	return info.ID + "@" + info.State.StartedAt
}

// Run 流式执行命令至结束；取消时 docker 模式按首标记回收容器进程，local 模式先 TERM 后 KILL 整个进程组。
func (b *Box) Run(ctx context.Context, e Exec) Result {
	if b == nil {
		return Result{ExitCode: -1, Err: errors.New("the current workspace has no execution environment")}
	}
	if b.cfg.Changed != nil {
		e.Out = settlingWriter{e.Out, &b.settle}
		defer b.cfg.Changed()
	}
	b.gate.RLock()
	defer b.gate.RUnlock()
	b.touch()
	defer b.touch()
	if b.cfg.Mode == ModeDocker {
		if err := b.Ensure(ctx); err != nil {
			return Result{ExitCode: -1, Err: err}
		}
		env, err := b.env(ctx)
		if err != nil {
			return Result{ExitCode: -1, Err: err}
		}
		// 伪终端退出会发送 HUP，提前忽略 HUP 并关闭 onlcr；残留进程由 Reap 按标记回收
		code, err := b.api.exec(ctx, b.cfg.Name, []string{dockerShell, "-lc", "trap '' HUP\nstty -onlcr 2>/dev/null\n" + e.Command}, append(env, e.Marks...), e.Out)
		if err != nil {
			if ctx.Err() != nil && len(e.Marks) > 0 {
				b.reapCancelled(ctx, e.Marks[0])
			}
			return Result{ExitCode: -1, Err: err}
		}
		return Result{ExitCode: code}
	}

	shell, err := localShell()
	if err != nil {
		return Result{ExitCode: -1, Err: err}
	}
	env, err := b.env(ctx)
	if err != nil {
		return Result{ExitCode: -1, Err: err}
	}
	cmd := exec.Command(shell, "-lc", e.Command)
	cmd.Dir = b.cfg.Dir
	cmd.Env = append(os.Environ(), append(env, e.Marks...)...)
	cmd.Stdout = e.Out
	cmd.Stderr = e.Out
	cmd.WaitDelay = killGrace // 防止子孙进程持有输出管道导致 Wait 无限阻塞
	// 独立进程组，取消时连同派生进程整组回收
	cmd.SysProcAttr = procenv.GroupAttr()
	if err := cmd.Start(); err != nil {
		return Result{ExitCode: -1, Err: err}
	}
	finished := make(chan struct{})
	grace := killGrace
	go func() {
		select {
		case <-finished:
			return
		case <-ctx.Done():
		}
		procenv.TermGroup(cmd.Process.Pid)
		select {
		case <-finished:
		case <-time.After(grace):
			procenv.KillGroup(cmd.Process.Pid)
		}
	}()
	err = cmd.Wait()
	close(finished)
	if err == nil || errors.Is(err, exec.ErrWaitDelay) {
		return Result{}
	}
	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return Result{ExitCode: ee.ExitCode()}
	}
	return Result{ExitCode: -1, Err: err}
}

func (b *Box) touch() { b.last.Store(time.Now().UnixNano()) }

func (b *Box) env(ctx context.Context) ([]string, error) {
	out, err := b.bridgeEnv(ctx)
	if err != nil {
		return nil, err
	}
	if b.cfg.Env != nil {
		out = append(out, b.cfg.Env()...)
	}
	return out, nil
}

// StopWhenIdle 在无活跃命令与终端，闲置超过 idle 且容器内仅有常驻进程时停止容器（保留容器与文件系统）。
func (b *Box) StopWhenIdle(ctx context.Context, idle time.Duration) (bool, error) {
	if b == nil || b.cfg.Mode != ModeDocker {
		return false, nil
	}
	if !b.gate.TryLock() {
		return false, nil
	}
	defer b.gate.Unlock()
	if time.Since(time.Unix(0, b.last.Load())) < idle {
		return false, nil
	}
	procs, err := b.api.top(ctx, b.cfg.Name)
	if cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, cmd := range procs {
		if !resident(cmd) {
			return false, nil
		}
	}
	b.stopRelay()
	if err := b.api.stop(ctx, b.cfg.Name); err != nil {
		return false, err
	}
	return true, nil
}

// StopOutsideTun 在现行策略要求 TUN 模式而运行中的容器没有 TUN 网卡（仍能直连）时立即停止容器，其中的命令、终端与后台进程随之结束；
// 下次使用时按现行策略重建。
func (b *Box) StopOutsideTun(ctx context.Context) (bool, error) {
	if b == nil || b.cfg.Mode != ModeDocker || !b.cfg.Network {
		return false, nil
	}
	pol, err := b.bridgePolicy(ctx)
	if err != nil || !pol.Tun {
		return false, err
	}
	info, err := b.api.inspect(ctx, b.cfg.Name)
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil || info.State == nil || !info.State.Running || dockersock.HasTun(info.HostConfig) {
		return false, err
	}
	b.stopRelay()
	// 按 ID 停止刚核对过的实例：并发的 Ensure 可能已按新策略重建了同名容器
	if err := b.api.stop(ctx, info.ID); err != nil {
		return false, err
	}
	return true, nil
}

// resident 判断容器内进程是否为固有常驻进程：init、sleep infinity 或网桥中继。
func resident(cmd string) bool {
	cmd = strings.TrimSpace(cmd)
	return cmd == "sleep infinity" ||
		strings.HasPrefix(cmd, "/sbin/docker-init") ||
		strings.HasPrefix(cmd, "docker-init") ||
		strings.Contains(cmd, "ocellus-workspace bridge-relay")
}

func RunningWorkspaces(ctx context.Context, socket, instance string) ([]int64, error) {
	api, err := newDockerAPI(socket)
	if err != nil {
		return nil, err
	}
	defer api.Close()
	return api.runningWorkspaces(ctx, instance)
}

// killGrace 为回收进程时 TERM 到 KILL 的宽限期（测试可覆写）。
var killGrace = 2 * time.Second

// Reap 在 docker 模式下扫描容器 /proc/*/environ，对携带 mark 的全部进程先 TERM 后 KILL（覆盖 setsid/nohup 子孙）。
func (b *Box) Reap(ctx context.Context, mark string) error {
	if b == nil || b.cfg.Mode != ModeDocker {
		return nil
	}
	_, err := b.api.exec(ctx, b.cfg.Name, []string{dockerShell, "-c", reapScript(mark, killGrace)}, nil, io.Discard)
	if cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
		return nil
	}
	return err
}

func reapScript(mark string, grace time.Duration) string {
	return fmt.Sprintf(`m=%s; l() { grep -lzxF -- "$m" /proc/[0-9]*/environ 2>/dev/null | sed 's|/proc/||; s|/environ||'; }; p=$(l); [ -n "$p" ] || exit 0; kill -TERM $p 2>/dev/null; i=0; while [ $i -lt %d ]; do sleep 0.2; p=$(l); [ -n "$p" ] || exit 0; i=$((i+1)); done; kill -KILL $p 2>/dev/null; exit 0`,
		shellQuote(mark), max(1, int(grace/(200*time.Millisecond))))
}

// reapCancelled 使用独立超时上下文回收被取消的容器命令，避免复用已取消 ctx。
func (b *Box) reapCancelled(ctx context.Context, mark string) {
	kctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), killGrace+10*time.Second)
	defer cancel()
	if err := b.Reap(kctx, mark); err != nil {
		slog.Warn("sandbox: reap processes in the container after a cancelled command", "container", b.cfg.Name, "err", err)
	}
}

// WorkspaceMountPath 保留目录绝对路径；Windows 盘符在 Linux 容器中作为顶层目录。
func WorkspaceMountPath(dir string) string {
	target := filepath.ToSlash(dir)
	if len(target) > 1 && target[1] == ':' {
		target = "/" + target
	}
	return target
}

// containerMatches 检查既有容器的镜像 ID，工作目录，挂载，网络模式，CapDrop 与 no-new-privileges 是否与配置一致。
func containerMatches(info *container.InspectResponse, cfg Config, imageID string) bool {
	if info == nil || info.Config == nil || info.HostConfig == nil || info.Image != imageID || info.Config.WorkingDir != WorkspaceMountPath(cfg.Dir) ||
		info.HostConfig.NetworkMode != cfg.networkMode() || dockersock.HasTun(info.HostConfig) != cfg.tun || !dropsAll(info.HostConfig.CapDrop) || !slices.ContainsFunc(info.HostConfig.SecurityOpt, isNoNewPrivileges) {
		return false
	}
	type bind struct {
		source string
		rw     bool
	}
	mounts := make(map[string]bind, len(info.Mounts))
	for _, m := range info.Mounts {
		if m.Type == mount.TypeBind {
			mounts[m.Destination] = bind{m.Source, m.RW}
		}
	}
	want := cfg.binds()
	if len(mounts) != len(want) {
		return false
	}
	for _, w := range want {
		if got, ok := mounts[w.Target]; !ok || filepath.Clean(got.source) != filepath.Clean(w.Source) || got.rw == w.ReadOnly {
			return false
		}
	}
	return true
}

// binds 组装容器绑定挂载：工作目录与数据目录原位可写（数据目录另挂 /root/.ocellus，检查点只读），存在的 ReadOnlyDirs 只读挂载。
func (cfg Config) binds() []mount.Mount {
	var out []mount.Mount
	for _, dir := range append([]string{cfg.Dir}, cfg.ExtraDirs...) {
		if cfg.OcellusDir != "" && Within(dir, cfg.OcellusDir) {
			continue
		}
		out = append(out, mount.Mount{Type: mount.TypeBind, Source: dir, Target: WorkspaceMountPath(dir)})
	}
	if cfg.OcellusDir != "" {
		checkpoints := filepath.Join(cfg.OcellusDir, layout.Checkpoints)
		targets := []string{WorkspaceMountPath(cfg.OcellusDir)}
		if t := targets[0]; t != layout.ContainerDir && !strings.HasPrefix(t, layout.ContainerDir+"/") {
			targets = append(targets, layout.ContainerDir)
		}
		for _, target := range targets {
			out = append(out, mount.Mount{Type: mount.TypeBind, Source: cfg.OcellusDir, Target: target},
				mount.Mount{Type: mount.TypeBind, Source: checkpoints, Target: target + "/" + layout.Checkpoints, ReadOnly: true})
		}
	}
	for _, dir := range cfg.ReadOnlyDirs {
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			out = append(out, mount.Mount{Type: mount.TypeBind, Source: dir, Target: WorkspaceMountPath(dir), ReadOnly: true})
		}
	}
	return out
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isNoNewPrivileges 识别 Docker 接受的 no-new-privileges 写法（含 :true 与 =true）。
func isNoNewPrivileges(opt string) bool {
	opt = strings.ReplaceAll(opt, "=", ":")
	return opt == noNewPrivileges || opt == noNewPrivileges+":true"
}

func dropsAll(dropped []string) bool {
	have := map[string]bool{}
	for _, c := range dropped {
		have[strings.TrimPrefix(strings.ToUpper(c), "CAP_")] = true
	}
	for _, c := range capDrop {
		if !have[c] {
			return false
		}
	}
	return true
}

// Within 按词法判断 dir 是否等于或位于 parent 之下（不解引用符号链接）。
func Within(dir, parent string) bool {
	rel, err := filepath.Rel(parent, dir)
	return err == nil && filepath.IsLocal(rel)
}
