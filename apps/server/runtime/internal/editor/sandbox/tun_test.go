package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/ccobcode/ocellus/runtime/dockersock"
)

// 默认网桥为 TUN 模式的沙箱：不认代理的程序也经网桥出网，端口状态如实来自目标；容器改不了网卡，重启后重新建立；关闭 TUN 模式后换回普通容器。
// 要真的 docker 与 ocellus-sandbox 镜像，以及编好的小程序（make workspace-helper）。
func TestTunSandboxSendsEverythingThroughTheBridge(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	pol := BridgePolicy{HasDefault: true, Tun: true}
	box, err := New(Config{Mode: ModeDocker, Dir: t.TempDir(), Network: true, Name: fmt.Sprintf("ocellus-tun-test-%d", os.Getpid()),
		Image: "ocellus-sandbox:latest", DockerSocket: testSocket(), Bridge: &BridgeHooks{
			ServeConn: fakeBridge,
			Policy:    func(context.Context) (BridgePolicy, error) { return pol, nil },
		}})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = box.Remove(context.Background()) })
	sh := func(script string) string {
		t.Helper()
		var out strings.Builder
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if res := box.Run(ctx, Exec{Command: script, Out: &out}); res.Err != nil {
			t.Fatalf("%s: %v", script, res.Err)
		}
		return strings.TrimSpace(out.String())
	}
	const probe = `python3 - <<'PY'
import socket
def state(port):
    s = socket.socket(); s.settimeout(3)
    try:
        s.connect(("203.0.113.1", port)); s.sendall(b"hi"); return s.recv(2).decode()
    except ConnectionRefusedError: return "refused"
    except TimeoutError: return "silent"
print(state(80), state(81), state(82))
PY`
	if got := sh(probe); got != "hi refused silent" {
		t.Errorf("open, refusing and silent ports read %q", got)
	}
	if got := sh("ls /sys/class/net | sort | tr '\\n' ' '"); !strings.Contains(got, "tun0") || strings.Contains(got, "eth0") {
		t.Errorf("the container's only way out is tun0, got %s", got)
	}
	// SIOCSIFFLAGS：把 tun0 设为停用。
	if got := sh(`python3 -c "import fcntl,socket,struct; fcntl.ioctl(socket.socket(), 0x8914, struct.pack('16sH14x', b'tun0', 0))" 2>&1`); !strings.Contains(got, "Operation not permitted") {
		t.Errorf("processes in the sandbox must not change its network: %s", got)
	}
	if got := sh("python3 -c \"import socket; socket.gethostbyname('example.com')\" 2>&1; echo $SECONDS"); !strings.Contains(got, "gaierror") || !strings.HasSuffix(got, "\n0") && !strings.HasSuffix(got, "\n1") {
		t.Errorf("a lookup the bridge cannot carry fails at once: %s", got)
	}
	if _, err := box.api.ContainerRestart(context.Background(), box.cfg.Name, client.ContainerRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := sh(probe); got != "hi refused silent" {
		t.Errorf("after a restart outside Ocellus: %q", got)
	}
	pol = BridgePolicy{}
	if got := sh("ls /sys/class/net"); strings.Contains(got, "tun0") || !strings.Contains(got, "eth0") {
		t.Errorf("without TUN mode the container is on the sandbox network again, got %s", got)
	}
}

// 打开 TUN 模式时，仍能直连的运行中容器立即停止，不等其中的后台进程结束；已经只走 TUN 网卡的、没有启用 TUN 模式的与没在运行的都不动。
func TestStopOutsideTunStopsOnlyASandboxThatCanStillConnectDirectly(t *testing.T) {
	dir := t.TempDir()
	socket, daemon := newFakeDockerd(t, dir)
	daemon.procs = append(daemon.procs, "python3 -m http.server 20000")
	pol := BridgePolicy{HasDefault: true}
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Network: true, Name: "c", Image: "img", DockerSocket: socket,
		Bridge: &BridgeHooks{Policy: func(context.Context) (BridgePolicy, error) { return pol, nil }}})
	if err != nil {
		t.Fatal(err)
	}
	expect := func(when string, stop bool) {
		t.Helper()
		if stopped, err := b.StopOutsideTun(context.Background()); err != nil || stopped != stop {
			t.Fatalf("%s: stopped = %v, want %v (%v)", when, stopped, stop, err)
		}
	}
	expect("the default bridge is not in TUN mode", false)
	pol.Tun = true
	tun, err := json.Marshal([]container.DeviceMapping{dockersock.TunDevice})
	if err != nil {
		t.Fatal(err)
	}
	daemon.devices = string(tun)
	expect("the container already goes out through its TUN card", false)
	daemon.devices = ""
	expect("the container can still connect directly", true)
	expect("the container is stopped already", false)
	if daemon.stops != 1 || daemon.stopOf != "c1" {
		t.Fatalf("stopped %d times (%q), want once, by the id just checked: a sandbox rebuilt under the same name is another container", daemon.stops, daemon.stopOf)
	}
}

// 容器由另一个调用启动、策略还没复核时，并发的 Ensure 自己也要复核一遍，不能把它当作核对过的。
func TestEnsureChecksAContainerAnotherCallHasOnlyStarted(t *testing.T) {
	dir := t.TempDir()
	socket, _ := newFakeDockerd(t, dir)
	changed := errors.New("the policy changed")
	started, release := make(chan struct{}), make(chan struct{})
	var reads atomic.Int32
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: "c", Image: "img", DockerSocket: socket,
		Bridge: &BridgeHooks{Policy: func(context.Context) (BridgePolicy, error) {
			switch reads.Add(1) {
			case 2: // 第一个调用启动了容器，停在复核之前
				close(started)
				<-release
			case 4: // 第二个调用的复核读到变更后的策略
				return BridgePolicy{}, changed
			}
			return BridgePolicy{}, nil
		}}})
	if err != nil {
		t.Fatal(err)
	}
	first := make(chan error, 1)
	go func() { first <- b.Ensure(context.Background()) }()
	<-started
	if err := b.Ensure(context.Background()); !errors.Is(err, changed) {
		t.Errorf("the second call took a container nobody had checked against the policy: %v", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if err := b.Ensure(context.Background()); err != nil || reads.Load() != 5 {
		t.Fatalf("a checked container is read against the policy once per call: %d reads, %v", reads.Load(), err)
	}
}

// 真容器：带着后台进程直连的沙箱在打开 TUN 模式时停止，下一条命令只剩 TUN 网卡；策略在容器启动期间变更时，第一条命令就已经在新策略下执行。
func TestTurningTunOnCutsARunningSandboxOff(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	var reads, tunFrom atomic.Int32
	tunFrom.Store(math.MaxInt32)
	box, err := New(Config{Mode: ModeDocker, Dir: t.TempDir(), Network: true, Name: fmt.Sprintf("ocellus-tun-switch-%d", os.Getpid()),
		Image: "ocellus-sandbox:latest", DockerSocket: testSocket(), Bridge: &BridgeHooks{
			ServeConn: fakeBridge,
			Policy: func(context.Context) (BridgePolicy, error) {
				return BridgePolicy{HasDefault: true, Tun: reads.Add(1) > tunFrom.Load()}, nil
			},
		}})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	t.Cleanup(func() { _ = box.Remove(context.Background()) })
	cards := func(script string) string {
		t.Helper()
		var out strings.Builder
		if res := box.Run(ctx, Exec{Command: script + "ls /sys/class/net", Out: &out}); res.Err != nil {
			t.Fatal(res.Err)
		}
		return out.String()
	}
	if got := cards("setsid nohup sleep 600 >/dev/null 2>&1 & "); !strings.Contains(got, "eth0") {
		t.Fatalf("without TUN mode the sandbox connects directly, got %s", got)
	}
	tunFrom.Store(0)
	if stopped, err := box.StopOutsideTun(ctx); err != nil || !stopped {
		t.Fatalf("stopped = %v, %v", stopped, err)
	}
	if info, err := box.api.inspect(ctx, box.cfg.Name); err != nil || info.State.Running {
		t.Fatalf("the sandbox is still running (%v)", err)
	}
	if got := cards(""); strings.Contains(got, "eth0") || !strings.Contains(got, "tun0") {
		t.Fatalf("the next command goes out through the TUN card only, got %s", got)
	}

	if err := box.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	reads.Store(0)
	tunFrom.Store(1) // 只有启动前的那次读取是旧策略
	if got := cards(""); strings.Contains(got, "eth0") || !strings.Contains(got, "tun0") {
		t.Fatalf("a policy changed while the container starts holds from the first command, got %s", got)
	}
}

// fakeBridge 是宿主网桥的 SOCKS5 一端：80 端口回显，81 端口拒绝，其余无法到达。
func fakeBridge(_ context.Context, c net.Conn) {
	defer c.Close()
	buf := make([]byte, 10)
	_, _ = io.ReadFull(c, buf[:3])
	_, _ = c.Write([]byte{5, 0})
	if _, err := io.ReadFull(c, buf); err != nil {
		return
	}
	code := map[byte]byte{80: 0, 81: 5}
	rep, ok := code[buf[9]]
	if !ok {
		rep = 4
	}
	_, _ = c.Write([]byte{5, rep, 0, 1, 0, 0, 0, 0, 0, 0})
	if rep == 0 {
		_, _ = io.Copy(c, c)
	}
}
