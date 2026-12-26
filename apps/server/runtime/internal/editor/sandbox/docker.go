package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/ccobcode/ocellus/runtime/dockersock"
)

// dockerAPI 封装本机 Docker Engine 客户端（Unix socket 或 Windows 命名管道）。
type dockerAPI struct{ *client.Client }

func newDockerAPI(socket string) (*dockerAPI, error) {
	host, err := dockerHost(strings.TrimSpace(socket))
	if err != nil {
		return nil, fmt.Errorf("sandbox: the docker socket is not available: %w", err)
	}
	c, err := client.New(client.WithHost(host))
	if err != nil {
		return nil, fmt.Errorf("sandbox: the docker socket is not available (%s): %v", host, err)
	}
	return &dockerAPI{c}, nil
}

func unixHost(socket string) (string, error) {
	path := dockersock.Resolve(socket)
	if _, err := os.Stat(path); err != nil {
		return "", err
	}
	return "unix://" + path, nil
}

// DockerImages 列出本机已打标签的去重排序镜像名。
func DockerImages(ctx context.Context, socket string) ([]string, error) {
	d, err := newDockerAPI(socket)
	if err != nil {
		return nil, err
	}
	defer d.Close()

	res, err := d.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return nil, err
	}
	tags := make([]string, 0)
	for _, image := range res.Items {
		for _, tag := range image.RepoTags {
			if tag != "" && tag != "<none>:<none>" {
				tags = append(tags, tag)
			}
		}
	}
	slices.Sort(tags)
	return slices.Compact(tags), nil
}

type mountError struct {
	msg string
	err error
}

func (e *mountError) Error() string { return e.msg }
func (e *mountError) Unwrap() error { return e.err }

var (
	notSharedRE = regexp.MustCompile(`(?i)path (\S.*?) is not shared`)
	missingRE   = regexp.MustCompile(`(?m)bind source path does not exist: (\S.*)$`)
)

const desktopHostMount = "/host_mnt/"

// explainMount 将 Docker Desktop 未共享目录或挂载源缺失报错转为可读提示（兼容 /host_mnt/ 前缀），其余错误原样返回。
func explainMount(err error) error {
	if err == nil {
		return nil
	}
	notShared := func(dir string) error {
		return &mountError{msg: fmt.Sprintf("Docker does not share the directory %s; add it under Settings → Resources → File sharing in Docker Desktop", dir), err: err}
	}
	message := strings.TrimSpace(err.Error())
	if m := notSharedRE.FindStringSubmatch(message); m != nil {
		return notShared(m[1])
	}
	if m := missingRE.FindStringSubmatch(message); m != nil {
		dir := strings.TrimSpace(m[1])
		if strings.HasPrefix(dir, desktopHostMount) {
			dir = dir[len(desktopHostMount)-1:]
		}
		if _, statErr := os.Stat(dir); statErr == nil {
			return notShared(dir)
		}
		return &mountError{msg: fmt.Sprintf("the directory is gone: %s", dir), err: err}
	}
	return err
}

func (d *dockerAPI) inspect(ctx context.Context, name string) (*container.InspectResponse, error) {
	res, err := d.ContainerInspect(ctx, name, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	return &res.Container, nil
}

func (d *dockerAPI) remove(ctx context.Context, name string) error {
	_, err := d.ContainerRemove(ctx, name, client.ContainerRemoveOptions{Force: true})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerAPI) create(ctx context.Context, cfg Config) error {
	config, host := createBody(cfg)
	if cfg.Network {
		if err := d.ensureNetwork(ctx); err != nil {
			return err
		}
	}
	_, err := d.ContainerCreate(ctx, client.ContainerCreateOptions{Name: cfg.Name, Config: config, HostConfig: host})
	return err
}

// createBody 构造工作空间容器配置：目录原位挂载，主进程 sleep infinity，资源限制 2 CPU / 2 GiB / 512 进程。
func createBody(cfg Config) (*container.Config, *container.HostConfig) {
	mounts := cfg.binds()
	withInit, pids := true, int64(512)
	host := &container.HostConfig{
		Mounts:        mounts,
		NetworkMode:   cfg.networkMode(),
		Init:          &withInit,
		RestartPolicy: container.RestartPolicy{Name: container.RestartPolicyUnlessStopped},
		CapDrop:       capDrop,
		SecurityOpt:   []string{noNewPrivileges},
		Resources:     container.Resources{PidsLimit: &pids, NanoCPUs: 2e9, Memory: 2 << 30},
	}
	if cfg.tun {
		dockersock.EnableTun(host)
	}
	config := &container.Config{
		Image:      cfg.Image,
		Cmd:        []string{"sleep", "infinity"},
		WorkingDir: WorkspaceMountPath(cfg.Dir),
		Hostname:   cfg.Name,
		Labels: map[string]string{
			labelWorkspace: strconv.FormatInt(cfg.WorkspaceID, 10),
			labelRole:      roleWorkspace,
			labelInstance:  cfg.Instance,
		},
	}
	return config, host
}

// 容器标签：闲置检查按 ocellus.workspace_id 与 ocellus.instance 过滤。
const (
	labelWorkspace = "ocellus.workspace_id"
	labelRole      = "ocellus.role"
	labelInstance  = "ocellus.instance"
	roleWorkspace  = "workspace"
	roleBlock      = "workspace-block"
)

func (d *dockerAPI) stop(ctx context.Context, name string) error {
	timeout := 5
	_, err := d.ContainerStop(ctx, name, client.ContainerStopOptions{Timeout: &timeout})
	if cerrdefs.IsNotFound(err) {
		return nil
	}
	return err
}

func (d *dockerAPI) top(ctx context.Context, name string) ([]string, error) {
	out, err := d.ContainerTop(ctx, name, client.ContainerTopOptions{})
	if err != nil {
		return nil, err
	}
	col := len(out.Titles) - 1
	for i, t := range out.Titles {
		if t == "CMD" || t == "COMMAND" {
			col = i
		}
	}
	cmds := make([]string, 0, len(out.Processes))
	for _, p := range out.Processes {
		if col >= 0 && col < len(p) {
			cmds = append(cmds, p[col])
		}
	}
	return cmds, nil
}

func (d *dockerAPI) runningWorkspaces(ctx context.Context, instance string) ([]int64, error) {
	filters := make(client.Filters).Add("label", labelWorkspace, labelInstance+"="+instance)
	res, err := d.ContainerList(ctx, client.ContainerListOptions{Filters: filters})
	if err != nil {
		return nil, err
	}
	var out []int64
	for _, c := range res.Items {
		if id, err := strconv.ParseInt(c.Labels[labelWorkspace], 10, 64); err == nil && id > 0 {
			out = append(out, id)
		}
	}
	return out, nil
}

func (d *dockerAPI) start(ctx context.Context, name string) error {
	_, err := d.ContainerStart(ctx, name, client.ContainerStartOptions{})
	return err
}

// exec 在容器伪终端内执行 cmd（合流输出至 out），ctx 取消时断开连接；流断开但进程仍在运行时报错。
func (d *dockerAPI) exec(ctx context.Context, name string, cmd, marks []string, out io.Writer) (int, error) {
	created, err := d.ExecCreate(ctx, name, client.ExecCreateOptions{
		AttachStdout: true, AttachStderr: true, TTY: true,
		Cmd: cmd,
		Env: append([]string{"HOME=/root", "TERM=dumb"}, marks...),
	})
	if err != nil {
		return -1, err
	}
	attached, err := d.ExecAttach(ctx, created.ID, client.ExecAttachOptions{TTY: true})
	if err != nil {
		return -1, err
	}
	defer attached.Close()
	// 劫持连接独立于 ctx，取消时主动关闭
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	if _, err := io.Copy(out, attached.Reader); err != nil {
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		return -1, err
	}
	return d.execExit(ctx, created.ID)
}

// run 在容器非 TTY 模式执行命令并分离 stdout/stderr。
func (d *dockerAPI) run(ctx context.Context, name string, cmd, env []string, dir string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	created, err := d.ExecCreate(ctx, name, client.ExecCreateOptions{
		AttachStdin: stdin != nil, AttachStdout: true, AttachStderr: true,
		Cmd: cmd, Env: append([]string{"HOME=/root"}, env...), WorkingDir: dir,
	})
	if err != nil {
		return -1, err
	}
	attached, err := d.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return -1, err
	}
	defer attached.Close()
	stop := context.AfterFunc(ctx, attached.Close)
	defer stop()
	if stdin != nil {
		go func() {
			_, _ = io.Copy(attached.Conn, stdin)
			_ = attached.CloseWrite()
		}()
	}
	if _, err := stdcopy.StdCopy(stdout, stderr, attached.Reader); err != nil {
		if ctx.Err() != nil {
			return -1, ctx.Err()
		}
		return -1, err
	}
	return d.execExit(ctx, created.ID)
}

// interactive 启动容器交互伪终端并返回双向原始流与 exec ID。
func (d *dockerAPI) interactive(ctx context.Context, name string, cmd, env []string, cols, rows int) (io.ReadWriteCloser, string, error) {
	created, err := d.ExecCreate(ctx, name, client.ExecCreateOptions{
		AttachStdin: true, AttachStdout: true, AttachStderr: true, TTY: true,
		Cmd: cmd, Env: env,
	})
	if err != nil {
		return nil, "", err
	}
	attached, err := d.ExecAttach(ctx, created.ID, client.ExecAttachOptions{
		TTY: true, ConsoleSize: client.ConsoleSize{Height: uint(rows), Width: uint(cols)},
	})
	if err != nil {
		return nil, "", err
	}
	return hijackedStream{attached.HijackedResponse}, created.ID, nil
}

// hijackedStream 包装劫持连接，读取走缓冲 Reader 以保留握手阶段已预读的输出。
type hijackedStream struct{ client.HijackedResponse }

func (s hijackedStream) Read(p []byte) (int, error)  { return s.Reader.Read(p) }
func (s hijackedStream) Write(p []byte) (int, error) { return s.Conn.Write(p) }
func (s hijackedStream) Close() error                { return s.Conn.Close() }

func (d *dockerAPI) resizeExec(ctx context.Context, id string, cols, rows int) error {
	_, err := d.ExecResize(ctx, id, client.ExecResizeOptions{Height: uint(rows), Width: uint(cols)})
	return err
}

// execExit 轮询等待容器进程退出码，补偿流关闭与状态更新的时间差。
func (d *dockerAPI) execExit(ctx context.Context, id string) (int, error) {
	for attempt := 0; ; attempt++ {
		out, err := d.ExecInspect(ctx, id, client.ExecInspectOptions{})
		if err != nil {
			return -1, err
		}
		if !out.Running {
			return out.ExitCode, nil
		}
		if attempt == 20 {
			return -1, errors.New("the exec connection broke while the process is still running")
		}
		select {
		case <-time.After(50 * time.Millisecond):
		case <-ctx.Done():
			return -1, ctx.Err()
		}
	}
}

// ensureImage 确保镜像存在于本机（缺失时拉取）并返回镜像 ID，用于比对重建后的同名标签。
func (d *dockerAPI) ensureImage(ctx context.Context, image string) (string, error) {
	info, err := d.ImageInspect(ctx, image)
	if err == nil {
		return info.ID, nil
	}
	if !cerrdefs.IsNotFound(err) {
		return "", err
	}
	pull, err := d.ImagePull(ctx, image, client.ImagePullOptions{})
	if err == nil {
		err = pull.Wait(ctx)
	}
	if err != nil {
		return "", fmt.Errorf("pull image %s: %w", image, err)
	}
	info, err = d.ImageInspect(ctx, image)
	if err != nil {
		return "", err
	}
	return info.ID, nil
}
