package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/client"

	"github.com/ccobcode/ocellus/runtime/dockersock"
)

var ErrContainerGone = errors.New("container is not running")

const (
	// helperPath 为容器辅助程序（cmd/ocellus-workspace）在容器内的路径。
	helperPath = "/usr/local/bin/ocellus-workspace"
	roleBlock  = "block"
)

type File struct {
	Path string
	Mode int64
	Data []byte
}

// ServiceSpec 定义常驻受限服务容器（无发布端口，经 DialExec 访问）。
type ServiceSpec struct {
	Name        string
	Image       string
	Cmd         []string
	WorkingDir  string
	Env         []string
	Labels      map[string]string
	Binds       []BindMount
	Files       []File
	Network     string
	NetworkRole string
	Limits      Limits
	ShmBytes    int64
}

type ServiceContainer struct {
	ID      string
	Labels  map[string]string
	Running bool
}

func (c *Client) ImageArch(ctx context.Context, imageRef string) (string, error) {
	ref := strings.TrimSpace(imageRef)
	if ref == "" {
		return "", ErrImageRequired
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return "", EngineError{err}
	}
	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	info, err := cli.ImageInspect(qctx, ref)
	if cerrdefs.IsNotFound(err) {
		return "", fmt.Errorf("%w: %s", ErrImageNotFound, ref)
	}
	if err != nil {
		return "", EngineError{err}
	}
	return info.Architecture, nil
}

// RunService 重建并启动常驻服务容器（先强制移除同名容器，启动前写入 Files，失败时回滚清理）。
func (c *Client) RunService(ctx context.Context, spec ServiceSpec) (string, error) {
	if strings.TrimSpace(spec.Image) == "" {
		return "", ErrImageRequired
	}
	if strings.TrimSpace(spec.Name) == "" || len(spec.Cmd) == 0 {
		return "", errors.New("service container name and command are required")
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return "", EngineError{err}
	}

	if spec.Network != "" && spec.Network != "none" {
		if err := ensureIsolatedNetwork(ctx, cli, spec.Network, spec.NetworkRole); err != nil {
			return "", EngineError{fmt.Errorf("prepare network %s: %w", spec.Network, err)}
		}
	}
	if _, err := cli.ContainerRemove(ctx, spec.Name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return "", EngineError{fmt.Errorf("remove previous container %s: %w", spec.Name, err)}
	}
	cfg, hostCfg := buildServiceConfigs(spec)
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{Name: spec.Name, Config: cfg, HostConfig: hostCfg})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return "", fmt.Errorf("%w: %s", ErrImageNotFound, spec.Image)
		}
		return "", EngineError{fmt.Errorf("create container %s: %w", spec.Name, err)}
	}
	id := created.ID
	fail := func(err error) (string, error) {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		_, _ = cli.ContainerRemove(cleanCtx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		cancel()
		return "", EngineError{err}
	}
	if len(spec.Files) > 0 {
		archive, err := tarFiles(spec.Files)
		if err != nil {
			return fail(err)
		}
		if _, err := cli.CopyToContainer(ctx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: archive}); err != nil {
			return fail(fmt.Errorf("copy files into %s: %w", spec.Name, err))
		}
	}
	if _, err := cli.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return fail(fmt.Errorf("start container %s: %w", spec.Name, err))
	}
	return id, nil
}

// buildServiceConfigs 保留宿主机别名原始解析，供调用方启动后配置不可达路由时解析真实地址。
func buildServiceConfigs(spec ServiceSpec) (*container.Config, *container.HostConfig) {
	lim := spec.Limits.normalized()
	withInit := true
	pids := lim.PidsLimit
	mounts := make([]mount.Mount, 0, len(spec.Binds))
	for _, b := range spec.Binds {
		mounts = append(mounts, mount.Mount{Type: mount.TypeBind, Source: b.Source, Target: b.Target, ReadOnly: b.ReadOnly})
	}
	cfg := &container.Config{
		Image:      spec.Image,
		Entrypoint: []string{},
		Cmd:        spec.Cmd,
		WorkingDir: spec.WorkingDir,
		Env:        spec.Env,
		Labels:     spec.Labels,
	}
	hostCfg := &container.HostConfig{
		Mounts:      mounts,
		Init:        &withInit,
		CapDrop:     []string{"ALL"},
		SecurityOpt: []string{"no-new-privileges"},
		ShmSize:     spec.ShmBytes,
		Resources: container.Resources{
			NanoCPUs:  lim.NanoCPUs,
			Memory:    lim.MemoryBytes,
			PidsLimit: &pids,
		},
	}
	if spec.Network != "" {
		hostCfg.NetworkMode = container.NetworkMode(spec.Network)
	}
	return cfg, hostCfg
}

func tarFiles(files []File) (io.Reader, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Name: strings.TrimPrefix(f.Path, "/"), Mode: f.Mode, Size: int64(len(f.Data)), ModTime: time.Now()}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, nil
}

// Block 以共享容器 id 网络命名空间的一次性辅助容器运行 helper block（见 runtime/sandbox）：仅授予 NET_ADMIN 并启用 no-new-privileges，
// 程序写入辅助容器自身（取自 image）的文件系统，目标容器内进程无法替换被执行的程序；非零退出返回 stderr。
func (c *Client) Block(ctx context.Context, id, image string, helper []byte, targets []string) error {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return EngineError{err}
	}
	return netHelper(ctx, cli, id, image, helper, append([]string{"block"}, targets...))
}

// netHelper 运行 helper 的网络配置子命令（block 或 tun-setup），args 首项为子命令。
func netHelper(ctx context.Context, cli *client.Client, id, image string, helper []byte, args []string) error {
	var devices []container.DeviceMapping
	if args[0] == "tun-setup" {
		devices = []container.DeviceMapping{dockersock.TunDevice}
	}
	created, err := cli.ContainerCreate(ctx, client.ContainerCreateOptions{
		Config: &container.Config{
			Image:        image,
			User:         "0:0",
			Entrypoint:   []string{helperPath},
			Cmd:          args,
			AttachStdout: true,
			AttachStderr: true,
			Labels:       map[string]string{"ocellus.role": roleBlock},
		},
		HostConfig: &container.HostConfig{
			NetworkMode: container.NetworkMode("container:" + id),
			CapDrop:     []string{"ALL"},
			CapAdd:      []string{"NET_ADMIN"},
			SecurityOpt: []string{"no-new-privileges"},
			Resources:   container.Resources{Devices: devices},
		},
	})
	if err != nil {
		return EngineError{fmt.Errorf("create the network helper container: %w", err)}
	}
	defer func() {
		cleanCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer cancel()
		_, _ = cli.ContainerRemove(cleanCtx, created.ID, client.ContainerRemoveOptions{Force: true})
	}()
	archive, err := tarFiles([]File{{Path: helperPath, Mode: 0o755, Data: helper}})
	if err != nil {
		return EngineError{err}
	}
	if _, err := cli.CopyToContainer(ctx, created.ID, client.CopyToContainerOptions{DestinationPath: "/", Content: archive}); err != nil {
		return EngineError{fmt.Errorf("copy the helper into the network helper container: %w", err)}
	}
	attached, err := cli.ContainerAttach(ctx, created.ID, client.ContainerAttachOptions{Stream: true, Stdout: true, Stderr: true})
	if err != nil {
		return EngineError{err}
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	if _, err := cli.ContainerStart(ctx, created.ID, client.ContainerStartOptions{}); err != nil {
		return EngineError{fmt.Errorf("start the network helper container: %w", err)}
	}
	var stderr bytes.Buffer
	if _, err := stdcopy.StdCopy(io.Discard, &stderr, attached.Reader); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	code, err := containerExitCode(ctx, cli, created.ID)
	if err != nil {
		return EngineError{err}
	}
	if code != 0 {
		return fmt.Errorf("%s %s exited %d: %s", helperPath, args[0], code, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// DialExec 以 root 运行容器内 cmd（TUN 网卡属 uid 0，镜像可能另设 USER），将其 stdin/stdout 封装为 net.Conn（stderr 丢弃）；连接生命周期独立于 ctx，由调用方关闭。
func (c *Client) DialExec(ctx context.Context, id string, cmd ...string) (net.Conn, error) {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return nil, EngineError{err}
	}
	created, err := cli.ExecCreate(ctx, id, client.ExecCreateOptions{User: "0:0", AttachStdin: true, AttachStdout: true, AttachStderr: true, Cmd: cmd})
	if err != nil {
		return nil, execErr(err)
	}
	attached, err := cli.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, EngineError{err}
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, io.Discard, attached.Reader)
		pw.CloseWithError(err)
	}()
	return &execConn{Conn: attached.Conn, out: pr, resp: attached.HijackedResponse}, nil
}

func execErr(err error) error {
	if cerrdefs.IsNotFound(err) || cerrdefs.IsConflict(err) {
		return fmt.Errorf("%w: %v", ErrContainerGone, err)
	}
	return EngineError{err}
}

// execConn 仅关闭当前劫持连接，保留共享 Engine 客户端。
type execConn struct {
	net.Conn
	out  *io.PipeReader
	resp client.HijackedResponse
	once sync.Once
}

func (c *execConn) Read(p []byte) (int, error) { return c.out.Read(p) }

func (c *execConn) Close() error {
	c.once.Do(func() {
		c.resp.Close()
		_ = c.out.Close()
	})
	return nil
}

func (c *Client) ListContainers(ctx context.Context, labels map[string]string) ([]ServiceContainer, error) {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return nil, EngineError{err}
	}
	qctx, cancel := context.WithTimeout(ctx, controlOpTimeout)
	defer cancel()
	filters := make(client.Filters)
	for k, v := range labels {
		filters = filters.Add("label", k+"="+v)
	}
	list, err := cli.ContainerList(qctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return nil, EngineError{err}
	}
	out := make([]ServiceContainer, 0, len(list.Items))
	for _, ctr := range list.Items {
		out = append(out, ServiceContainer{ID: ctr.ID, Labels: ctr.Labels, Running: ctr.State == container.StateRunning})
	}
	return out, nil
}

func (c *Client) ContainerEnv(ctx context.Context, id string) ([]string, error) {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return nil, EngineError{err}
	}
	qctx, cancel := context.WithTimeout(ctx, controlOpTimeout)
	defer cancel()
	res, err := cli.ContainerInspect(qctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, EngineError{err}
	}
	if res.Container.Config == nil {
		return nil, nil
	}
	return res.Container.Config.Env, nil
}

func (c *Client) RemoveContainer(ctx context.Context, id string) error {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return EngineError{err}
	}
	rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if _, err := cli.ContainerRemove(rctx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); err != nil && !cerrdefs.IsNotFound(err) {
		return EngineError{err}
	}
	return nil
}

// HostAddrs 返回宿主机各网卡的非回环地址，作为容器 block 的不可达路由目标。
func HostAddrs() []string {
	addrs, _ := net.InterfaceAddrs()
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() {
			out = append(out, n.IP.String())
		}
	}
	return out
}
