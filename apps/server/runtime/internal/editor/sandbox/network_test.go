package sandbox

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
)

// 开了网络的沙箱连不到宿主机 (只听回环的端口经 host.docker.internal, 听所有地址的端口经宿主机自己的各个地址), 也连不到同一网络上的
// 另一个沙箱, 也连不到云元数据; 容器里的进程改不回去, 换掉容器里的辅助程序也不影响重启后的重挡. 要真的 docker 与 ocellus-sandbox 镜像, 以及编好的小程序 (make workspace-helper).
func TestNetworkedSandboxCannotReachTheHostOrOtherSandboxes(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	ctx := context.Background()
	listen := func(addr string) int {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		go func() {
			for {
				c, err := l.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
		return l.Addr().(*net.TCPAddr).Port
	}
	loopback, all := listen("127.0.0.1:0"), listen("0.0.0.0:0")
	newBox := func(name string) *Box {
		box, err := New(Config{Mode: ModeDocker, Dir: t.TempDir(), Network: true, Name: fmt.Sprintf("ocellus-net-test-%s-%d", name, os.Getpid()),
			Image: "ocellus-sandbox:latest", DockerSocket: testSocket()})
		if err != nil {
			t.Skipf("没有可用的 docker: %v", err)
		}
		t.Cleanup(func() { _ = box.Remove(context.Background()) })
		return box
	}
	box, peer := newBox("a"), newBox("b")
	sh := func(b *Box, script string) string {
		var out strings.Builder
		ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		if res := b.Run(ctx, Exec{Command: script, Out: &out}); res.Err != nil {
			if strings.Contains(res.Err.Error(), "make workspace-helper") {
				t.Skip(res.Err)
			}
			t.Fatalf("%s: %v", script, res.Err)
		}
		return out.String()
	}
	if ip := strings.TrimSpace(sh(peer, "hostname -i")); ip != "" {
		sh(peer, "nohup python3 -m http.server 8080 >/dev/null 2>&1 &")
		time.Sleep(time.Second)
		targets := []string{fmt.Sprintf("host.docker.internal:%d", loopback), ip + ":8080"}
		for _, a := range hostAddrs() {
			if !strings.Contains(a, ":") {
				targets = append(targets, fmt.Sprintf("%s:%d", a, all))
			}
		}
		for _, target := range targets {
			got := sh(box, fmt.Sprintf("timeout 3 bash -c 'exec 3<>/dev/tcp/%s/%s' 2>/dev/null && echo open || echo closed",
				target[:strings.LastIndex(target, ":")], target[strings.LastIndex(target, ":")+1:]))
			if strings.TrimSpace(got) != "closed" {
				t.Errorf("%s should be unreachable from the sandbox: %s", target, got)
			}
		}
	}
	// 169.254.0.0/16 (云元数据) 有不可达路由 (/proc/net/route 里小端十六进制的网段与掩码).
	if got := sh(box, `awk '$2=="0000FEA9" && $8=="0000FFFF"' /proc/net/route`); strings.TrimSpace(got) == "" {
		t.Errorf("the cloud metadata range should be blocked: %s", sh(box, "cat /proc/net/route"))
	}
	if err := box.installHelper(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sh(box, helperPath+" block 10.9.9.9 2>&1; echo exit=$?"); !strings.Contains(got, "operation not permitted") {
		t.Errorf("processes in the sandbox must not change its routes: %s", got)
	}
	// 容器里的进程把辅助程序换成什么都不做的脚本: 宿主重挡时不执行容器里的这份程序.
	sh(box, "printf '#!/bin/sh\nexit 0\n' > "+helperPath)
	// Docker 在 Ocellus 背后重启容器 (重启策略, Docker Desktop 重启, 手动 docker restart) 换了网络命名空间: 下一条命令之前要重挡.
	if _, err := box.api.ContainerRestart(ctx, box.cfg.Name, client.ContainerRestartOptions{}); err != nil {
		t.Fatal(err)
	}
	probe := fmt.Sprintf("timeout 3 bash -c 'exec 3<>/dev/tcp/host.docker.internal/%d' 2>/dev/null && echo open || echo closed", loopback)
	if got := strings.TrimSpace(sh(box, probe)); got != "closed" {
		t.Errorf("after a restart outside Ocellus the host should stay unreachable: %s", got)
	}
}
