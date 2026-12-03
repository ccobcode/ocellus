package sandbox

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"fmt"
	"io"
	"time"

	"github.com/moby/moby/client"
)

// helper/ 嵌入由 make workspace-helper 构建的各架构 Linux 辅助程序 gzip 产物.
//
//go:embed all:helper
var helperFiles embed.FS

const helperPath = "/usr/local/bin/ocellus-workspace"

// HelperBinary 解压返回指定 Linux 架构的容器辅助程序二进制.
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

// install 按镜像架构将辅助程序写入容器 helperPath.
func (d *dockerAPI) install(ctx context.Context, name, image string) error {
	info, err := d.ImageInspect(ctx, image)
	if err != nil {
		return err
	}
	bin, err := HelperBinary(info.Architecture)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: helperPath[1:], Mode: 0o755, Size: int64(len(bin)), ModTime: time.Now()}); err != nil {
		return err
	}
	if _, err := tw.Write(bin); err != nil {
		return err
	}
	if err := tw.Close(); err != nil {
		return err
	}
	_, err = d.CopyToContainer(ctx, name, client.CopyToContainerOptions{DestinationPath: "/", Content: &buf})
	if err != nil {
		return fmt.Errorf("put the workspace helper into the sandbox: %w", err)
	}
	return nil
}
