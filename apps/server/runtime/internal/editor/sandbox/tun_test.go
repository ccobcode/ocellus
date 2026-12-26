package sandbox

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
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
