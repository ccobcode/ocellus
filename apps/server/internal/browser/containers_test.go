package browser

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/docker"
)

// fakeEngine 是假的 Docker: 每个容器背后是一个假的浏览器服务, dial 连到它. shared 不为空时所有容器都连这一个 (单组织的测试用,
// 它认最近一个容器的令牌).
type fakeEngine struct {
	mu       sync.Mutex
	imageErr error
	blockErr error
	seq      int
	ctrs     map[string]*fakeCtr
	shared   *fakeBrowserServer
	sharedTS *httptest.Server
	runs     []docker.ServiceSpec
	blocks   []fakeBlock
	removed  []string
	// runGate 不为空时, RunService 先等它关闭 (模拟启动中).
	runGate chan struct{}
}

type fakeBlock struct{ id, image, helper string }

type fakeCtr struct {
	id      string
	spec    docker.ServiceSpec
	running bool
	server  *fakeBrowserServer
	ts      *httptest.Server
}

func newFakeEngine() *fakeEngine { return &fakeEngine{ctrs: map[string]*fakeCtr{}} }

func (e *fakeEngine) ImageArch(context.Context, string) (string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.imageErr != nil {
		return "", e.imageErr
	}
	return "arm64", nil
}

func (e *fakeEngine) RunService(_ context.Context, spec docker.ServiceSpec) (string, error) {
	e.mu.Lock()
	gate := e.runGate
	e.mu.Unlock()
	if gate != nil {
		<-gate
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for id, c := range e.ctrs {
		if c.spec.Name == spec.Name {
			e.removeLocked(id)
		}
	}
	e.seq++
	c := &fakeCtr{id: fmt.Sprintf("ctr%04d", e.seq), spec: spec, running: true}
	token := envValue(spec.Env, "BROWSER_TOKEN")
	if e.shared != nil {
		e.shared.mu.Lock()
		e.shared.token = token
		e.shared.dead = false
		e.shared.mu.Unlock()
		c.server, c.ts = e.shared, e.sharedTS
	} else {
		c.server, c.ts = newFakeBrowserServer(token)
	}
	e.ctrs[c.id] = c
	e.runs = append(e.runs, spec)
	return c.id, nil
}

func (e *fakeEngine) Block(_ context.Context, id, image string, helper []byte, targets []string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.ctrs[id]; c == nil || !c.running {
		return docker.ErrContainerGone
	}
	e.blocks = append(e.blocks, fakeBlock{id: id, image: image, helper: string(helper)})
	return e.blockErr
}

func (e *fakeEngine) DialExec(ctx context.Context, id string, cmd ...string) (net.Conn, error) {
	e.mu.Lock()
	c := e.ctrs[id]
	e.mu.Unlock()
	if c == nil || !c.running {
		return nil, fmt.Errorf("%w: %s", docker.ErrContainerGone, id)
	}
	if !slices.Equal(cmd, []string{helperPath, "dial", serviceAddr}) {
		return nil, fmt.Errorf("unexpected dial command %v", cmd)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", c.ts.Listener.Addr().String())
}

func (e *fakeEngine) ListContainers(_ context.Context, labels map[string]string) ([]docker.ServiceContainer, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	var out []docker.ServiceContainer
	for _, c := range e.ctrs {
		match := true
		for k, v := range labels {
			match = match && c.spec.Labels[k] == v
		}
		if match {
			out = append(out, docker.ServiceContainer{ID: c.id, Labels: c.spec.Labels, Running: c.running})
		}
	}
	return out, nil
}

func (e *fakeEngine) ContainerEnv(_ context.Context, id string) ([]string, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if c := e.ctrs[id]; c != nil {
		return c.spec.Env, nil
	}
	return nil, errors.New("no such container")
}

func (e *fakeEngine) RemoveContainer(_ context.Context, id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.removeLocked(id)
	return nil
}

func (e *fakeEngine) removeLocked(id string) {
	c := e.ctrs[id]
	if c == nil {
		return
	}
	delete(e.ctrs, id)
	e.removed = append(e.removed, id)
	if c.ts != e.sharedTS {
		c.ts.Close()
	}
}

// container 是组织 orgID 在假 Docker 里的容器 (没有时为 nil).
func (e *fakeEngine) container(orgID int64) *fakeCtr {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, c := range e.ctrs {
		if c.spec.Labels[labelOrg] == strconv.FormatInt(orgID, 10) {
			return c
		}
	}
	return nil
}

// kill 模拟组织 orgID 的容器崩溃: 它停了, 连进去的执行连接断了, 里面的热态没了.
func (e *fakeEngine) kill(orgID int64) {
	c := e.container(orgID)
	e.mu.Lock()
	c.running = false
	e.mu.Unlock()
	c.ts.CloseClientConnections()
	c.server.mu.Lock()
	clear(c.server.sessions)
	c.server.mu.Unlock()
}

// die 模拟组织 orgID 的容器崩溃而宿主连进去的连接还开着: 新连接拨不进去, 留着的连接上的请求被直接断开.
func (e *fakeEngine) die(orgID int64) {
	c := e.container(orgID)
	e.mu.Lock()
	c.running = false
	e.mu.Unlock()
	c.server.mu.Lock()
	c.server.dead = true
	clear(c.server.sessions)
	c.server.mu.Unlock()
}

func (e *fakeEngine) runCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.runs)
}

func (e *fakeEngine) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	for id := range e.ctrs {
		e.removeLocked(id)
	}
}

func envValue(env []string, key string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, key+"="); ok {
			return v
		}
	}
	return ""
}

// testConfig 是测试用的容器配置: 浏览器服务代码在一个临时目录里.
func testConfig(t *testing.T) Config {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "server.mjs"), []byte("// service"), 0o644); err != nil {
		t.Fatal(err)
	}
	return Config{
		Home:          t.TempDir(),
		ServiceDir:    dir,
		MaxContainers: 2,
		IdleStop:      time.Hour,
		NanoCPUs:      2e9,
		MemoryBytes:   2 << 30,
		PidsLimit:     1024,
		ShmBytes:      512 << 20,
		Helper:        func(arch string) ([]byte, error) { return []byte("helper-" + arch), nil },
	}
}

func newTestPool(t *testing.T) (*pool, *fakeEngine) {
	t.Helper()
	eng := newFakeEngine()
	t.Cleanup(eng.close)
	return newPool(eng, testConfig(t)), eng
}

func mustAcquire(t *testing.T, p *pool, orgID int64) *orgContainer {
	t.Helper()
	c, err := p.acquire(context.Background(), orgID, true)
	if err != nil {
		t.Fatalf("acquire(%d): %v", orgID, err)
	}
	p.release(c)
	return c
}

// 第一次需要时拉起组织容器 (镜像, 标签, 配额, 只读代码挂载, 隔离网络, 不发布端口, 随机令牌, 启动后以特权执行断开宿主机),
// 之后复用它; 只查看的调用不拉起容器; 同一组织并发拉起只起一个.
func TestPoolStartsOnDemandAndReuses(t *testing.T) {
	p, eng := newTestPool(t)
	ctx := context.Background()
	if _, err := p.acquire(ctx, 7, false); !errors.Is(err, errNoContainer) {
		t.Fatalf("acquire without start = %v, want errNoContainer", err)
	}
	if eng.runCount() != 0 {
		t.Fatalf("a view must not start a container")
	}

	var wg sync.WaitGroup
	got := make([]*orgContainer, 4)
	for i := range got {
		wg.Go(func() { got[i] = mustAcquire(t, p, 7) })
	}
	wg.Wait()
	for _, c := range got[1:] {
		if c != got[0] {
			t.Fatalf("concurrent acquires got different containers")
		}
	}
	if eng.runCount() != 1 {
		t.Fatalf("started %d containers for one organization, want 1", eng.runCount())
	}
	spec := eng.runs[0]
	if spec.Image != Image || spec.Network != containerNetwork || spec.Name != p.name(7) || !strings.HasPrefix(spec.Name, "ocellus-") {
		t.Fatalf("spec = %+v", spec)
	}
	if spec.Labels[labelRole] != containerRole || spec.Labels[labelOrg] != "7" || spec.Labels[labelInstance] != p.instance || spec.Labels[labelCode] == "" ||
		spec.Labels[labelStrict] != "false" {
		t.Fatalf("labels = %v", spec.Labels)
	}
	if spec.Limits.NanoCPUs != 2e9 || spec.Limits.MemoryBytes != 2<<30 || spec.Limits.PidsLimit != 1024 || spec.ShmBytes != 512<<20 {
		t.Fatalf("limits = %+v shm %d", spec.Limits, spec.ShmBytes)
	}
	if len(spec.Binds) != 1 || !spec.Binds[0].ReadOnly || spec.Binds[0].Target != serviceMount {
		t.Fatalf("binds = %+v", spec.Binds)
	}
	if len(spec.Files) != 1 || spec.Files[0].Path != helperPath || string(spec.Files[0].Data) != "helper-arm64" {
		t.Fatalf("files = %+v", spec.Files)
	}
	if tok := envValue(spec.Env, "BROWSER_TOKEN"); len(tok) != 64 || envValue(spec.Env, "BROWSER_LISTEN_ADDR") != serviceAddr {
		t.Fatalf("env = %v", spec.Env)
	}
	if len(eng.blocks) != 1 || eng.blocks[0].image != Image || eng.blocks[0].helper != "helper-arm64" || eng.ctrs[eng.blocks[0].id] == nil {
		t.Fatalf("blocks = %+v", eng.blocks)
	}

	mustAcquire(t, p, 8)
	if a, b := envValue(eng.runs[0].Env, "BROWSER_TOKEN"), envValue(eng.runs[1].Env, "BROWSER_TOKEN"); a == b {
		t.Fatalf("two organizations' containers share a token")
	}
}

// 运行中的容器数到了上限时拉起新组织的容器返回 ErrBusy, 已有的组织照常; 删掉一个 (组织删除) 之后就能拉起.
func TestPoolCapsContainers(t *testing.T) {
	p, eng := newTestPool(t)
	mustAcquire(t, p, 1)
	mustAcquire(t, p, 2)
	if _, err := p.acquire(context.Background(), 3, true); !errors.Is(err, ErrBusy) || !strings.Contains(err.Error(), "limit 2") {
		t.Fatalf("third organization = %v, want ErrBusy naming the limit", err)
	}
	mustAcquire(t, p, 1)
	p.remove(context.Background(), 1)
	if eng.container(1) != nil {
		t.Fatalf("removing an organization left its container")
	}
	mustAcquire(t, p, 3)
	if p.count() != 2 {
		t.Fatalf("count = %d, want 2", p.count())
	}
}

// 没有热态会话, 没人在用的容器持续 IdleStop 后删掉; 有热态会话或正在用的不删.
func TestPoolStopsIdleContainers(t *testing.T) {
	p, eng := newTestPool(t)
	p.cfg.IdleStop = 20 * time.Millisecond
	p.cfg.MaxContainers = 3
	ctx := context.Background()
	mustAcquire(t, p, 1)
	loaded := eng.container(1).server
	loaded.mu.Lock()
	loaded.sessions["41"] = nil
	loaded.mu.Unlock()
	busy, err := p.acquire(ctx, 2, true)
	if err != nil {
		t.Fatal(err)
	}
	mustAcquire(t, p, 3)

	p.sweep(ctx)
	time.Sleep(30 * time.Millisecond)
	got, unknown := p.sweep(ctx)
	if len(unknown) != 0 || len(got[1]) != 1 {
		t.Fatalf("sweep = %v unknown %v", got, unknown)
	}
	if eng.container(3) != nil || p.hasContainer(3) {
		t.Fatalf("an idle container was not stopped")
	}
	if eng.container(1) == nil || eng.container(2) == nil {
		t.Fatalf("a container with a live session or a user was stopped")
	}
	p.release(busy)
	p.sweep(ctx)
	time.Sleep(30 * time.Millisecond)
	p.sweep(ctx)
	if eng.container(2) != nil {
		t.Fatalf("a container idle since its last use was not stopped")
	}
}

// 启动对账: 运行中的, 同一份代码建的容器 (读回的令牌认得) 接手; 代码换过的, 停了的删掉; 别的实例的不动.
func TestPoolReconcileAdoptsOrRemovesStrays(t *testing.T) {
	cfg := testConfig(t)
	eng := newFakeEngine()
	t.Cleanup(eng.close)
	before := newPool(eng, cfg)
	mustAcquire(t, before, 1)
	mustAcquire(t, before, 2)
	eng.container(2).spec.Labels[labelCode] = "older-code"
	other := newPool(eng, Config{Home: t.TempDir(), ServiceDir: cfg.ServiceDir, MaxContainers: 1, Helper: cfg.Helper})
	mustAcquire(t, other, 5)

	// 进程重启: 新的 pool 不认识这些容器.
	after := newPool(eng, cfg)
	after.sweep(context.Background())
	if !after.hasContainer(1) || eng.container(1) == nil || eng.runCount() != 3 {
		t.Fatalf("the running container of the same code was not adopted")
	}
	if eng.container(2) != nil || after.hasContainer(2) {
		t.Fatalf("a container built from other code was adopted")
	}
	if eng.container(5) == nil {
		t.Fatalf("reconcile touched another instance's container")
	}
	if _, err := after.running[1].client.ListSessions(context.Background()); err != nil {
		t.Fatalf("adopted container does not take the read-back token: %v", err)
	}

	eng.kill(1)
	after.sweep(context.Background())
	if eng.container(1) != nil || after.hasContainer(1) {
		t.Fatalf("a stopped container was kept")
	}
}

// 组织网桥策略在进程停机期间改成 strict: 重启对账不接管按旧策略 (有网络) 建的容器, 删掉它.
func TestPoolReconcileSkipsContainersOfAnotherBridgePolicy(t *testing.T) {
	cfg := testConfig(t)
	eng := newFakeEngine()
	t.Cleanup(eng.close)
	mustAcquire(t, newPool(eng, cfg), 1)

	cfg.BridgePolicy = func(context.Context, int64) (bool, bool) { return true, true }
	after := newPool(eng, cfg)
	after.sweep(context.Background())
	if after.hasContainer(1) || eng.container(1) != nil {
		t.Fatalf("a container built under another bridge policy was adopted")
	}
	mustAcquire(t, after, 1)
	if spec := eng.container(1).spec; spec.Network != "none" || spec.Labels[labelStrict] != "true" {
		t.Fatalf("the replacement is not a strict container: %+v", spec)
	}
}

// 删除时组织容器还在启动: 等它启动完再删, 它不留在池里.
func TestPoolRemoveWaitsForAStartingContainer(t *testing.T) {
	p, eng := newTestPool(t)
	gate := make(chan struct{})
	eng.mu.Lock()
	eng.runGate = gate
	eng.mu.Unlock()
	started := make(chan error, 1)
	go func() {
		c, err := p.acquire(context.Background(), 1, true)
		if err == nil {
			p.release(c)
		}
		started <- err
	}()
	for {
		p.mu.Lock()
		starting := p.starting[1] != nil
		p.mu.Unlock()
		if starting {
			break
		}
		time.Sleep(time.Millisecond)
	}
	removed := make(chan struct{})
	go func() {
		p.remove(context.Background(), 1)
		close(removed)
	}()
	select {
	case <-removed:
		t.Fatalf("remove returned while the container was still starting")
	case <-time.After(20 * time.Millisecond):
	}
	close(gate)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	<-removed
	if p.hasContainer(1) || eng.container(1) != nil {
		t.Fatalf("a container that was starting during removal survived it")
	}
}

// 容器崩溃: 宿主连不进去时记下它没了, 不拉起的调用得到 errNoContainer, 拉起的调用换一个新容器.
func TestPoolReplacesCrashedContainer(t *testing.T) {
	p, eng := newTestPool(t)
	first := mustAcquire(t, p, 1)
	eng.kill(1)
	if _, err := first.client.ListSessions(context.Background()); err == nil || !first.gone.Load() {
		t.Fatalf("dialing a stopped container: err %v gone %v", err, first.gone.Load())
	}
	if _, err := p.acquire(context.Background(), 1, false); !errors.Is(err, errNoContainer) {
		t.Fatalf("acquire after crash = %v, want errNoContainer", err)
	}
	if second := mustAcquire(t, p, 1); second == first || eng.runCount() != 2 {
		t.Fatalf("the crashed container was not replaced")
	}
}

// 拉不起容器 (镜像不在, 断开宿主机失败, 代码不在) 是 ErrUnavailable, 半路建出的容器随之删掉; 健康说明原因.
func TestPoolStartFailures(t *testing.T) {
	p, eng := newTestPool(t)
	ctx := context.Background()
	if err := p.health(ctx); err != nil {
		t.Fatalf("health = %v", err)
	}
	eng.imageErr = fmt.Errorf("%w: %s", docker.ErrImageNotFound, Image)
	if _, err := p.acquire(ctx, 1, true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("missing image = %v", err)
	}
	if err := p.health(ctx); err == nil || !strings.Contains(err.Error(), "make sandbox-image") {
		t.Fatalf("health with a missing image = %v", err)
	}
	eng.imageErr = nil
	eng.blockErr = errors.New("operation not permitted")
	if _, err := p.acquire(ctx, 1, true); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "off the host's network") {
		t.Fatalf("failed block = %v", err)
	}
	if eng.container(1) != nil {
		t.Fatalf("a container whose network block failed was kept")
	}
	eng.blockErr = nil
	if err := os.Remove(filepath.Join(p.cfg.ServiceDir, "server.mjs")); err != nil {
		t.Fatal(err)
	}
	if err := p.health(ctx); err == nil || !strings.Contains(err.Error(), "make browser-ready") {
		t.Fatalf("health without the service code = %v", err)
	}
}
