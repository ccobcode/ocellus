package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/ccobcode/ocellus/runtime/dockersock"
)

// helper/ 嵌入由 make workspace-helper 构建的各架构 Linux 辅助程序 gzip 产物。
//
//go:embed all:helper
var helperFiles embed.FS

const helperPath = "/usr/local/bin/ocellus-workspace"

// HelperBinary 解压返回指定 Linux 架构的容器辅助程序二进制。
func HelperBinary(arch string) ([]byte, error) {
	gz, err := helperFiles.ReadFile("helper/ocellus-workspace-linux-" + arch + ".gz")
	if err != nil {
		return nil, fmt.Errorf("this Ocellus build has no workspace helper for linux/%s (build it with make workspace-helper)", arch)
	}
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(r)
}

// helperFor 按镜像架构取辅助程序。
func (d *dockerAPI) helperFor(ctx context.Context, image string) ([]byte, error) {
	info, err := d.ImageInspect(ctx, image)
	if err != nil {
		return nil, err
	}
	return HelperBinary(info.Architecture)
}

// helperArchive 将辅助程序打包为写入容器根目录的 tar 流。
func helperArchive(bin []byte) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: helperPath[1:], Mode: 0o755, Size: int64(len(bin)), ModTime: time.Now()}); err != nil {
		return nil, err
	}
	if _, err := tw.Write(bin); err != nil {
		return nil, err
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// install 按镜像架构将辅助程序写入容器 helperPath。
func (d *dockerAPI) install(ctx context.Context, name, image string) error {
	bin, err := d.helperFor(ctx, image)
	if err != nil {
		return err
	}
	archive, err := helperArchive(bin)
	if err != nil {
		return err
	}
	if _, err := d.CopyToContainer(ctx, name, client.CopyToContainerOptions{DestinationPath: "/", Content: archive}); err != nil {
		return fmt.Errorf("put the workspace helper into the sandbox: %w", err)
	}
	return nil
}

// removeHelper 删除一次性辅助容器（不用 AutoRemove: netHelper 要在流结束后再读退出码，自动删除会与等待竞争）。调用方取消后照样删；
// 删除失败只记 Warn，不改变 netHelper 的结果。
func (d *dockerAPI) removeHelper(ctx context.Context, id, target string) {
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	if _, err := d.ContainerRemove(rctx, id, client.ContainerRemoveOptions{Force: true}); err != nil && !cerrdefs.IsNotFound(err) {
		slog.Warn("sandbox: remove the helper container", "container", id, "target", target, "err", err)
	}
}

// netHelper 以共享目标容器网络命名空间的一次性辅助容器运行 helper 的网络配置子命令（block 或 tun-setup）：仅授予 NET_ADMIN 并启用 no-new-privileges，
// 程序写入辅助容器自身（取自镜像）的文件系统，目标容器内进程无法替换被执行的程序。非零退出时返回 stderr。
func (d *dockerAPI) netHelper(ctx context.Context, target, image string, args []string) error {
	bin, err := d.helperFor(ctx, image)
	if err != nil {
		return err
	}
	archive, err := helperArchive(bin)
	if err != nil {
		return err
	}
	var devices []container.DeviceMapping
	if args[0] == "tun-setup" {
		devices = []container.DeviceMapping{dockersock.TunDevice}
	}
	created, err := d.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:        image,
			User:         "0:0",
			Entrypoint:   []string{helperPath},
			Cmd:          args,
			AttachStdout: true,
			AttachStderr: true,
			Labels:       map[string]string{labelRole: roleBlock},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode("container:" + target),
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"NET_ADMIN"},
			SecurityOpt: []string{"no-new-privileges"},
			Resources:   container.Resources{Devices: devices},
		},
	})
	if err != nil {
		return err
	}
	defer d.removeHelper(ctx, created.ID, target)
	if _, err := d.CopyToContainer(ctx, created.ID, client.CopyToContainerOptions{DestinationPath: "/", Content: archive}); err != nil {
		return err
	}
	attached, err := d.ContainerAttach(ctx, created.ID, client.ContainerAttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return err
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	if _, err := d.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return err
	}
	var stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(io.Discard, &stderr, attached.Reader); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	wait := d.ContainerWait(ctx, created.ID, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case res := <-wait.Result:
		if res.StatusCode != 0 {
			return fmt.Errorf("exit %d: %s", res.StatusCode, strings.TrimSpace(stderr.String()))
		}
		return nil
	case err := <-wait.Error:
		return err
	}
}
