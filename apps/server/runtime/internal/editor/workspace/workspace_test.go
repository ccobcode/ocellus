package workspace

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// fakeDocker 是一个只认识"删容器"的 Docker 守护进程（unix socket）：记下收到的每个请求，删容器按 removeStatus 回答。
// 其它请求（检查镜像、创建容器 ...）一律回 500：清理不该走到那里。客户端协商 API 版本的 /_ping 照答，不记。
type fakeDocker struct {
	mu           sync.Mutex
	requests     []string
	removeStatus int
	running      string // 非空时，运行中的容器列表与每个容器的详情都照此回答（容器详情的 JSON），stop 成功
}

func newFakeDocker(t *testing.T, removeStatus int) (socket string, d *fakeDocker) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "ocellusws")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket = filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	d = &fakeDocker{removeStatus: removeStatus}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/_ping" {
			w.Header().Set("Api-Version", "1.43")
			return
		}
		d.mu.Lock()
		d.requests = append(d.requests, r.Method+" "+r.URL.Path)
		d.mu.Unlock()
		if r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/containers/") {
			w.WriteHeader(d.removeStatus)
			return
		}
		if d.running != "" {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case strings.HasSuffix(r.URL.Path, "/containers/json"):
				fmt.Fprint(w, `[{"Id":"c1","Labels":{"ocellus.workspace_id":"7"}}]`)
				return
			case strings.HasSuffix(r.URL.Path, "/json"):
				fmt.Fprint(w, d.running)
				return
			case strings.HasSuffix(r.URL.Path, "/stop"):
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		http.Error(w, "unexpected", http.StatusInternalServerError)
	})}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket, d
}

func (d *fakeDocker) seen() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

// fixedSandbox 是测试用的执行配置：每个工作空间都是同一个模式，镜像与 socket。
func fixedSandbox(mode sandbox.Mode, image, socket string) func(int64) (sandbox.Mode, string, string) {
	return func(int64) (sandbox.Mode, string, string) { return mode, image, socket }
}

func providerWithWorkspaceDir(t *testing.T, mode sandbox.Mode, socket string) (*Provider, string) {
	t.Helper()
	p := &Provider{Root: t.TempDir(), Sandbox: fixedSandbox(mode, "no-such-image:latest", socket)}
	dir := p.Dir(7)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p, dir
}

// docker 模式的环境说明写出工作空间实际用的镜像与挂载点，不替镜像报发行版。
func TestEnvironmentNamesTheImage(t *testing.T) {
	p := &Provider{Root: "/runtime/workspaces", Sandbox: fixedSandbox(sandbox.ModeDocker, "ocellus-sandbox:latest", "")}
	env := p.Environment(1)
	if !strings.Contains(env, "ocellus-sandbox:latest") || !strings.Contains(env, "/runtime/workspaces/1") || strings.Contains(env, "Kali") {
		t.Fatalf("env = %q", env)
	}
}

// 两种模式的环境说明都把工作目录（cwd）与按顺序列出的工作空间路径分开写；docker 模式按原路径挂载，写明文件工具与 bash 只到这些路径，不出现 /workspace。
func TestLocalEnvironmentNamesTheOSAndTheWorkingDirectory(t *testing.T) {
	p := &Provider{Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	p.External.SetWorkspace(3, "/site", "/shared")
	env := p.Environment(3)
	if !strings.HasPrefix(env, "os: "+hostOS()+" (") ||
		!strings.Contains(env, `cwd: "/site"`+"\n"+`workspace paths: ["/site","/shared"]`) {
		t.Fatalf("local env = %q", env)
	}
	p.Sandbox = fixedSandbox(sandbox.ModeDocker, "", "")
	env = p.Environment(3)
	if !strings.Contains(env, `cwd: "/site"`+"\n"+`workspace paths: ["/site","/shared"]`) ||
		!strings.Contains(env, "file tools and bash can access only the listed paths") || strings.Contains(env, "/workspace") {
		t.Fatalf("Docker env = %q", env)
	}
}

func TestDirectoriesDefaultOnlyWhenNoneAreSelected(t *testing.T) {
	p := &Provider{Root: t.TempDir()}
	if paths := p.Paths(7); len(paths) != 1 || paths[0] != p.ManagedDir(7) {
		t.Fatalf("default paths: %v", paths)
	}
	first, second := filepath.Join(t.TempDir(), "missing"), t.TempDir()
	p.External.SetWorkspace(7, first, second)
	if paths := p.Paths(7); len(paths) != 2 || paths[0] != first || paths[1] != second || p.Dir(7) != first {
		t.Fatalf("selected paths: %v", paths)
	}
	if _, err := p.ensureDir(7); err == nil {
		t.Fatal("不存在的已选目录不能回退到默认目录")
	}
}

// 清理只删容器：不确保它存在（镜像缺失时清理永远做不完，也不该为了删而去拉镜像，创建容器）。容器本来就不存在算成功。
func TestRemovingAWorkspaceOnlyDeletesTheContainerAndTreatsAMissingOneAsDone(t *testing.T) {
	for _, status := range []int{http.StatusNoContent, http.StatusNotFound} {
		socket, docker := newFakeDocker(t, status)
		p, dir := providerWithWorkspaceDir(t, sandbox.ModeDocker, socket)
		if err := p.Remove(context.Background(), 7, os.RemoveAll); err != nil {
			t.Fatalf("容器删除返回 %d 应算成功: %v", status, err)
		}
		if got := docker.seen(); len(got) != 1 || !strings.HasPrefix(got[0], "DELETE ") || !strings.HasSuffix(strings.Fields(got[0])[1], "-workspace-7") {
			t.Fatalf("只该发一个删容器的请求 (不确保容器存在): %v", got)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("工作空间目录应删掉: %v", err)
		}
	}
}

// 删容器失败，或者连沙箱都构造不出来（docker 不可用）：都是错误，调用方据此知道没清干净，不能当成"没有沙箱"。
func TestRemovingAWorkspaceReportsTheSandboxErrors(t *testing.T) {
	t.Run("删容器失败", func(t *testing.T) {
		socket, _ := newFakeDocker(t, http.StatusInternalServerError)
		p, _ := providerWithWorkspaceDir(t, sandbox.ModeDocker, socket)
		if err := p.Remove(context.Background(), 7, os.RemoveAll); err == nil {
			t.Fatal("删容器失败应返回错误")
		}
	})
	t.Run("沙箱构造不出来", func(t *testing.T) {
		p, _ := providerWithWorkspaceDir(t, sandbox.ModeDocker, filepath.Join(t.TempDir(), "no-such.sock"))
		if err := p.Remove(context.Background(), 7, os.RemoveAll); err == nil || !strings.Contains(err.Error(), "docker socket") {
			t.Fatalf("docker 不可用应返回错误: %v", err)
		}
	})
	t.Run("本地模式没有容器可删", func(t *testing.T) {
		p, dir := providerWithWorkspaceDir(t, sandbox.ModeLocal, "")
		if err := p.Remove(context.Background(), 7, os.RemoveAll); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("工作空间目录应删掉: %v", err)
		}
	})
}

// 命令与闲置检查用的是同一个执行环境（它记着工作空间最近一次活动）；删工作空间时一起丢掉。
func TestCommandsAndTheIdleCheckShareOneBoxPerWorkspace(t *testing.T) {
	p := &Provider{Root: t.TempDir(), Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	w, err := p.Open(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	b, _ := p.box(1)
	p.mu.Unlock()
	if w.Box() != b || b == nil {
		t.Fatal("Open 拿到的执行环境要和闲置检查的是同一个")
	}
	if err := p.Remove(context.Background(), 1, os.RemoveAll); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	again, _ := p.box(1)
	p.mu.Unlock()
	if again == b {
		t.Fatal("删工作空间之后不再用原来的执行环境")
	}
}

// 工作空间目录头一次建出来时（打开工作空间，检查点要目录，控制台往里写文件，哪一条路都一样）在初始化之后调一次 Seed；已有的目录不调。
func TestSeedRunsOnceWhenTheDirectoryIsFirstMade(t *testing.T) {
	var seeded []string
	p := &Provider{Root: t.TempDir(), Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	p.Seed = func(id int64, dir string) {
		if _, err := os.Stat(filepath.Join(dir, layout.Files, ".gitignore")); err != nil {
			t.Errorf("Seed 在初始化之后: %v", err)
		}
		seeded = append(seeded, filepath.Base(dir))
	}
	ctx := context.Background()
	if _, err := p.Open(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := p.EnsureDir(2); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Files(ctx, 3, true); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Files(ctx, 4, false); err == nil {
		t.Fatal("只是查看不建目录")
	}
	if err := os.MkdirAll(p.Dir(5), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{1, 2, 3, 5} {
		if err := p.EnsureDir(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Open(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if strings.Join(seeded, ",") != "1,2,3" {
		t.Fatalf("Seed 只在头一次建出目录时调: %v", seeded)
	}
}

// 准备一个工作空间的沙箱（可能在拉镜像）不挡别的工作空间；同一个工作空间同时打开只准备一次，各调用方按自己的期限等；
// 打开的过程中被 Rebuild 了，这次的结果不进缓存，下次打开重新准备。
func TestOpeningAWorkspaceDoesNotHoldUpTheOthers(t *testing.T) {
	release := map[int64]chan struct{}{1: make(chan struct{}), 3: make(chan struct{})}
	var mu sync.Mutex
	calls := map[int64]int{}
	old := ensureBox
	ensureBox = func(ctx context.Context, id int64, _ *sandbox.Box) error {
		mu.Lock()
		calls[id]++
		ch := release[id]
		mu.Unlock()
		if ch == nil {
			return nil
		}
		select {
		case <-ch:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	defer func() { ensureBox = old }()
	count := func(id int64) int { mu.Lock(); defer mu.Unlock(); return calls[id] }
	p := &Provider{Root: t.TempDir()}
	ctx := context.Background()

	type result struct {
		w   any
		err error
	}
	opened := make(chan result, 2)
	for range 2 {
		go func() { w, err := p.Open(ctx, 1); opened <- result{w, err} }()
	}
	time.Sleep(100 * time.Millisecond)
	begin := time.Now()
	if _, err := p.Open(ctx, 2); err != nil || time.Since(begin) > 500*time.Millisecond {
		t.Fatalf("工作空间 1 在准备时, 工作空间 2 照常打开: %v (%s)", err, time.Since(begin))
	}
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	if _, err := p.Open(short, 1); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("等工作空间 1 的调用方按自己的期限返回: %v", err)
	}
	close(release[1])
	a, b := <-opened, <-opened
	if a.err != nil || b.err != nil || a.w != b.w {
		t.Fatalf("同时打开拿到同一个结果: %+v %+v", a, b)
	}
	if _, err := p.Open(ctx, 1); err != nil || count(1) != 1 {
		t.Fatalf("工作空间 1 只准备一次, 之后走缓存: 准备了 %d 次, %v", count(1), err)
	}

	got := make(chan error, 1)
	go func() { _, err := p.Open(ctx, 3); got <- err }()
	time.Sleep(100 * time.Millisecond)
	if err := p.Rebuild(ctx, 3); err != nil {
		t.Fatal(err)
	}
	close(release[3])
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	if _, err := p.Open(ctx, 3); err != nil || count(3) != 2 {
		t.Fatalf("打开期间被 Rebuild 的结果不进缓存, 下次重新准备: 准备了 %d 次, %v", count(3), err)
	}
}

// 保存设置后，已打开的工作空间从下一次使用起按新的执行模式与镜像执行，生效值没变的照旧用原来的句柄；
// 换镜像不删容器（留给下次使用时按漂移重建），换回主机模式时容器无人再用，当场删除。
func TestSavedSandboxSettingsReachAnOpenWorkspace(t *testing.T) {
	old := ensureBox
	ensureBox = func(context.Context, int64, *sandbox.Box) error { return nil }
	defer func() { ensureBox = old }()
	socket, docker := newFakeDocker(t, http.StatusNoContent)
	mode, image := sandbox.ModeLocal, "one"
	p := &Provider{Root: t.TempDir(), Sandbox: func(id int64) (sandbox.Mode, string, string) {
		if id == 8 {
			return sandbox.ModeLocal, "", ""
		}
		return mode, image, socket
	}}
	ctx := context.Background()
	open := func(id int64) Workspace {
		t.Helper()
		w, err := p.Open(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	host, other := open(7), open(8)
	if host.Box().Docker() {
		t.Fatal("主机模式不该用容器")
	}

	mode = sandbox.ModeDocker
	p.SandboxChanged(ctx)
	one := open(7)
	if !one.Box().Uses(sandbox.ModeDocker, "one", socket) {
		t.Fatal("改成沙箱模式后, 已打开的工作空间仍在宿主机上执行")
	}
	if open(8) != other {
		t.Fatal("生效值没变的工作空间不该重新打开")
	}

	image = "two"
	p.SandboxChanged(ctx)
	if !open(7).Box().Uses(sandbox.ModeDocker, "two", socket) {
		t.Fatal("换镜像后仍按旧镜像执行")
	}
	if got := docker.seen(); len(got) != 0 {
		t.Fatalf("换镜像不动容器, 收到 %v", got)
	}

	mode = sandbox.ModeLocal
	p.SandboxChanged(ctx)
	if open(7).Box().Docker() {
		t.Fatal("改回主机模式后仍在容器里执行")
	}
	if got := docker.seen(); len(got) != 1 || !strings.HasPrefix(got[0], "DELETE ") {
		t.Fatalf("改回主机模式时删除不再使用的容器, 收到 %v", got)
	}
}

// 巡检补停出口策略要求 TUN 模式而仍能直连的沙箱：关闭了闲置停止也照查；策略读不出来时不停，下一轮再查。
func TestPatrolStopsASandboxOutsideTheTunBridge(t *testing.T) {
	socket, docker := newFakeDocker(t, http.StatusNoContent)
	docker.running = `{"Id":"c1","State":{"Running":true},"HostConfig":{}}`
	var policyErr error
	p := &Provider{Root: t.TempDir(), Network: true, Sandbox: fixedSandbox(sandbox.ModeDocker, "img", socket),
		Bridge: &BridgeProvider{Policy: func(context.Context, int64) (sandbox.BridgePolicy, error) {
			return sandbox.BridgePolicy{HasDefault: true, Tun: true}, policyErr
		}}}
	stops := func() (n int) {
		for _, r := range docker.seen() {
			if strings.HasSuffix(r, "/containers/c1/stop") {
				n++
			}
		}
		return n
	}
	policyErr = errors.New("the database is down")
	if err := p.patrolOnce(context.Background(), 0); err != nil || stops() != 0 {
		t.Fatalf("策略读不出来时不停: 停了 %d 次, %v", stops(), err)
	}
	policyErr = nil
	if err := p.patrolOnce(context.Background(), 0); err != nil || stops() != 1 {
		t.Fatalf("仍能直连的沙箱停了 %d 次, 应为 1 次: %v", stops(), err)
	}
}

func TestMemoryScopeFollowsEffectiveSandboxMode(t *testing.T) {
	p := &Provider{Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	if p.UsesSandbox(7) {
		t.Fatal("local workspace marked sandboxed")
	}
	p.Sandbox = func(id int64) (sandbox.Mode, string, string) {
		if id == 7 {
			return sandbox.ModeDocker, "img", ""
		}
		return sandbox.ModeLocal, "", ""
	}
	if !p.UsesSandbox(7) || p.UsesSandbox(8) {
		t.Fatal("workspace overrides were ignored")
	}
}

func TestSandboxMemoryDocker(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST not set")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	global := filepath.Join(root, "home", "memory", "MEMORY.md")
	if err := os.MkdirAll(filepath.Dir(global), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte("global"), 0600); err != nil {
		t.Fatal(err)
	}
	// 用唯一的工作空间 id，碰不到用户已有的容器。
	id := int64(time.Now().UnixNano())
	p := &Provider{Root: filepath.Join(root, "workspaces"), Sandbox: fixedSandbox(sandbox.ModeDocker, "ocellus-sandbox:latest", os.Getenv("AGENT_SANDBOX_DOCKER_SOCKET"))}
	ws, err := p.Open(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ws.Box().Remove(context.Background()) })
	if err := ws.Ocellus().Write(layout.Memory+"/"+layout.MemoryIndex, "workspace"); err != nil {
		t.Fatal(err)
	}
	// 工作空间目录在容器里挂在同一个路径，也挂在容器的 ~/.ocellus；运行时目录的全局记忆不挂进去
	var out strings.Builder
	index := ws.OcellusPath(layout.Memory + "/" + layout.MemoryIndex)
	result := ws.Box().Run(context.Background(), sandbox.Exec{Command: "cat '" + index + "' ~/.ocellus/memory/MEMORY.md; test ! -e '" + global + "'", Out: &out})
	if result.Err != nil || result.ExitCode != 0 || out.String() != "workspaceworkspace" {
		t.Fatalf("sandbox memory: %+v %q", result, out.String())
	}
}
