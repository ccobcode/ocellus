package sandbox

import (
	"context"
	"fmt"
	"net"
	"strings"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// 沙箱网络隔离策略：未启用网络时使用 none；默认网桥为 TUN 模式时同样使用 none，另由宿主建立 TUN 网卡，流量全部进入该网桥；其余接入关闭容器互通（enable_icc=false）的 bridge 网络，
// 容器每次启动后由宿主拉起共享其网络命名空间的一次性辅助容器运行 helper block，写入宿主机与云元数据不可达路由（容器内无 NET_ADMIN 无法恢复），并移除 NET_RAW 防止原始帧绕过。
const sandboxNetwork = "ocellus-sandbox"

// capDrop 移除容器危险能力：MKNOD 防止在挂载工作目录内创建设备文件，NET_RAW 防止绕过路由隔离；其余默认能力留给安装软件包等常规操作。
var capDrop = []string{"MKNOD", "NET_RAW"}

// noNewPrivileges 禁止容器进程经 setuid 或文件能力提权。
const noNewPrivileges = "no-new-privileges"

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

// block 在容器每次新启动后写入宿主机不可达路由（幂等替换）；执行的程序来自辅助容器自身，沙箱容器内进程无从篡改。
func (b *Box) block(ctx context.Context, run string) error {
	id, _, _ := strings.Cut(run, "@")
	if err := b.api.netHelper(ctx, id, b.cfg.Image, append([]string{"block"}, hostAddrs()...)); err != nil {
		return fmt.Errorf("sandbox: keep the container off the host's network: %w", err)
	}
	return nil
}

// tunSetup 在容器每次新启动后建立 TUN 网卡与默认路由；容器内没有 NET_ADMIN，改不了网卡与路由。
func (b *Box) tunSetup(ctx context.Context, run string) error {
	id, _, _ := strings.Cut(run, "@")
	if err := b.api.netHelper(ctx, id, b.cfg.Image, []string{"tun-setup"}); err != nil {
		return fmt.Errorf("sandbox: set up the container's TUN device: %w", err)
	}
	return nil
}
