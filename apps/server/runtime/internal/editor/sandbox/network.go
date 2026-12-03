package sandbox

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// 沙箱网络隔离策略: 未启用网络时使用 none; 启用时接入关闭容器互通 (enable_icc=false) 的 bridge 网络,
// 容器每次启动后经特权执行 helper block 写入宿主机地址不可达路由 (容器内无 NET_ADMIN 无法恢复), 并移除 NET_RAW 防止原始帧绕过.
const sandboxNetwork = "ocellus-sandbox"

// capDrop 移除容器危险能力: MKNOD 防止在挂载工作目录内创建设备文件, NET_RAW 防止绕过路由隔离.
var capDrop = []string{"MKNOD", "NET_RAW"}

func (cfg Config) networkMode() container.NetworkMode {
	if cfg.Network {
		return sandboxNetwork
	}
	return "none"
}

func (d *dockerAPI) ensureNetwork(ctx context.Context) error {
	if _, err := d.NetworkInspect(ctx, sandboxNetwork, client.NetworkInspectOptions{}); err == nil {
		return nil
	} else if !cerrdefs.IsNotFound(err) {
		return err
	}
	_, err := d.NetworkCreate(ctx, sandboxNetwork, client.NetworkCreateOptions{
		Driver:  "bridge",
		Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"},
		Labels:  map[string]string{labelRole: roleWorkspace},
	})
	if cerrdefs.IsConflict(err) {
		return nil
	}
	return err
}

func hostAddrs() []string {
	addrs, _ := net.InterfaceAddrs()
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// block 在容器每次新启动后写入宿主机不可达路由 (幂等替换).
func (b *Box) block(ctx context.Context) error {
	if err := b.installHelper(ctx); err != nil {
		return err
	}
	var stdout, stderr bytes.Buffer
	code, err := b.api.run(ctx, b.cfg.Name, true, append([]string{helperPath, "block"}, hostAddrs()...), nil, "/", nil, &stdout, &stderr)
	if err == nil && code != 0 {
		err = fmt.Errorf("exit %d: %s", code, strings.TrimSpace(stderr.String()))
	}
	if err != nil {
		return fmt.Errorf("sandbox: keep the container off the host's network: %w", err)
	}
	return nil
}
