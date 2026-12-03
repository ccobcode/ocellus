package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/hashicorp/yamux"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

var (
	ErrImageNotFound = errors.New("docker image not found locally")
	ErrTimeout       = errors.New("container execution timed out")
	ErrInterrupted   = errors.New("container execution interrupted")
)

const (
	defaultNanoCPUs    = int64(2e9)
	defaultMemoryBytes = int64(1 << 30)
	defaultPidsLimit   = int64(256)
	controlOpTimeout   = 20 * time.Second
	cleanupTimeout     = 15 * time.Second
)

type BindMount struct {
	Source   string
	Target   string
	ReadOnly bool
}

type PortMapping struct {
	Protocol      string // tcp | udp
	HostPort      int
	ContainerPort int
}

// Limits 是容器配额; 零值字段使用 DefaultLimits().
type Limits struct {
	NanoCPUs    int64
	MemoryBytes int64
	PidsLimit   int64
}

func DefaultLimits() Limits {
	return Limits{
		NanoCPUs:    defaultNanoCPUs,
		MemoryBytes: defaultMemoryBytes,
		PidsLimit:   defaultPidsLimit,
	}
}

func (l Limits) normalized() Limits {
	def := DefaultLimits()
	if l.NanoCPUs <= 0 {
		l.NanoCPUs = def.NanoCPUs
	}
	if l.MemoryBytes <= 0 {
		l.MemoryBytes = def.MemoryBytes
	}
	if l.PidsLimit <= 0 {
		l.PidsLimit = def.PidsLimit
	}
	return l
}

// BridgeRelaySpec 在一次性容器内启动 ocellus-workspace bridge-relay 并将流复用给宿主网桥服务.
type BridgeRelaySpec struct {
	HelperPath string
	ListenAddr string
	ServeConn  func(ctx context.Context, conn net.Conn)
}

type RunSpec struct {
	Name        string
	Image       string
	Entrypoint  []string
	WorkingDir  string
	Binds       []BindMount
	Files       []File
	Env         []string
	Ports       []PortMapping
	Stdin       []byte
	Labels      map[string]string
	Network     string
	NetworkRole string
	BridgeRelay *BridgeRelaySpec
	Limits      Limits
	Timeout     time.Duration
}

type RunOutcome struct {
	ExitCode int
}

// LocalImageTags 返回本地可用镜像引用集合 (含去 docker.io/library 前缀的短名与 RepoDigest).
func (c *Client) LocalImageTags(ctx context.Context) (map[string]bool, error) {
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return nil, EngineError{err}
	}

	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	res, err := cli.ImageList(qctx, client.ImageListOptions{})
	if err != nil {
		return nil, EngineError{err}
	}
	out := make(map[string]bool, len(res.Items)*2)
	for _, img := range res.Items {
		if img.ID != "" {
			out[img.ID] = true
		}
		for _, tag := range img.RepoTags {
			if tag == "" || tag == "<none>:<none>" {
				continue
			}
			recordImageRef(out, tag)
		}
		for _, digest := range img.RepoDigests {
			if digest == "" || strings.HasSuffix(digest, "<none>") {
				continue
			}
			recordImageRef(out, digest)
		}
	}
	return out, nil
}

func recordImageRef(dst map[string]bool, ref string) {
	dst[ref] = true
	if trimmed, ok := strings.CutPrefix(ref, "docker.io/library/"); ok {
		dst[trimmed] = true
	} else if trimmed, ok := strings.CutPrefix(ref, "docker.io/"); ok {
		dst[trimmed] = true
	}
}

func (c *Client) HasImage(ctx context.Context, imageRef string) (bool, error) {
	ref := strings.TrimSpace(imageRef)
	if ref == "" {
		return false, ErrImageRequired
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return false, EngineError{err}
	}

	qctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, err = cli.ImageInspect(qctx, ref)
	if cerrdefs.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, EngineError{err}
	}
	return true, nil
}

func (c *Client) CleanupByLabel(ctx context.Context, labels map[string]string) (int, error) {
	if len(labels) == 0 {
		return 0, nil
	}
	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return 0, EngineError{err}
	}

	qctx, cancel := context.WithTimeout(ctx, controlOpTimeout)
	defer cancel()
	filters := make(client.Filters)
	for k, v := range labels {
		filters = filters.Add("label", k+"="+v)
	}
	list, err := cli.ContainerList(qctx, client.ContainerListOptions{All: true, Filters: filters})
	if err != nil {
		return 0, EngineError{err}
	}
	removed := 0
	var firstErr error
	for _, ctr := range list.Items {
		rctx, rcancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		_, rerr := cli.ContainerRemove(rctx, ctr.ID, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
		rcancel()
		if rerr != nil && !cerrdefs.IsNotFound(rerr) {
			if firstErr == nil {
				firstErr = EngineError{rerr}
			}
			continue
		}
		removed++
	}
	return removed, firstErr
}

// RunOnce 执行一次性隔离容器, 将合并的 stdout/stderr 流式送交 onChunk, 结束时强制清理容器与匿名卷.
func (c *Client) RunOnce(ctx context.Context, spec RunSpec, onChunk func([]byte)) (outcome RunOutcome, retErr error) {
	if strings.TrimSpace(spec.Image) == "" {
		return RunOutcome{}, ErrImageRequired
	}
	if len(spec.Entrypoint) == 0 {
		return RunOutcome{}, errors.New("container entrypoint is required")
	}
	if ctx.Err() != nil {
		return RunOutcome{}, ErrInterrupted
	}

	cli, err := c.open(c.resolveSocket())
	if err != nil {
		return RunOutcome{}, EngineError{err}
	}

	prepCtx, cancelPrep := context.WithTimeout(ctx, controlOpTimeout)
	defer cancelPrep()
	if _, err := cli.ImageInspect(prepCtx, spec.Image); err != nil {
		if ctx.Err() != nil {
			return RunOutcome{}, ErrInterrupted
		}
		if cerrdefs.IsNotFound(err) {
			return RunOutcome{}, fmt.Errorf("%w: %s", ErrImageNotFound, spec.Image)
		}
		return RunOutcome{}, EngineError{fmt.Errorf("inspect image %s: %w", spec.Image, err)}
	}

	if spec.Network != "" && spec.Network != "none" {
		if err := ensureIsolatedNetwork(prepCtx, cli, spec.Network, spec.NetworkRole); err != nil {
			if ctx.Err() != nil {
				return RunOutcome{}, ErrInterrupted
			}
			return RunOutcome{}, EngineError{fmt.Errorf("prepare network %s: %w", spec.Network, err)}
		}
	}

	runSpec := spec
	if spec.BridgeRelay != nil {
		// 先用 sleep infinity 常驻, 确保 bridge-relay 绑定好回环后再经 Exec 执行实际规则, 消除竞态.
		runSpec.Entrypoint = []string{"sleep", "infinity"}
		runSpec.Stdin = nil
	}
	cfg, hostCfg, err := buildRunConfigs(runSpec)
	if err != nil {
		return RunOutcome{}, err
	}

	// 在有界非取消上下文中创建容器, 确保中途取消也能拿到 ID 或按名回收, 避免孤儿容器泄漏.
	createCtx, cancelCreate := context.WithTimeout(context.WithoutCancel(ctx), controlOpTimeout)
	created, err := cli.ContainerCreate(createCtx, client.ContainerCreateOptions{
		Name:       spec.Name,
		Config:     cfg,
		HostConfig: hostCfg,
	})
	cancelCreate()
	if err != nil {
		if spec.Name != "" {
			cleanCtx, cancelClean := context.WithTimeout(context.Background(), cleanupTimeout)
			_, _ = cli.ContainerRemove(cleanCtx, spec.Name, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
			cancelClean()
		}
		if ctx.Err() != nil {
			return RunOutcome{}, ErrInterrupted
		}
		return RunOutcome{}, EngineError{fmt.Errorf("create container: %w", err)}
	}
	if created.ID == "" {
		return RunOutcome{}, EngineError{errors.New("docker returned an empty container ID")}
	}
	id := created.ID
	defer func() {
		cleanCtx, cancelClean := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cancelClean()
		if _, rerr := cli.ContainerRemove(cleanCtx, id, client.ContainerRemoveOptions{Force: true, RemoveVolumes: true}); rerr != nil && !cerrdefs.IsNotFound(rerr) {
			if retErr == nil {
				retErr = EngineError{fmt.Errorf("remove container %s: %w", shortID(id), rerr)}
			}
		}
	}()

	if len(spec.Files) > 0 {
		archive, err := tarFiles(spec.Files)
		if err != nil {
			return RunOutcome{}, EngineError{err}
		}
		if _, err := cli.CopyToContainer(prepCtx, id, client.CopyToContainerOptions{DestinationPath: "/", Content: archive}); err != nil {
			return RunOutcome{}, EngineError{fmt.Errorf("copy files into container: %w", err)}
		}
	}

	execCtx := ctx
	var cancelExec context.CancelFunc
	if spec.Timeout > 0 {
		execCtx, cancelExec = context.WithTimeout(ctx, spec.Timeout)
		defer cancelExec()
	}

	if spec.BridgeRelay != nil {
		return c.runOnceWithBridgeRelay(ctx, execCtx, cli, id, spec, onChunk)
	}

	attached, err := cli.ContainerAttach(execCtx, id, client.ContainerAttachOptions{
		Stream: true,
		Stdin:  len(spec.Stdin) > 0,
		Stdout: true,
		Stderr: true,
	})
	if err != nil {
		return RunOutcome{}, classifyRunErr(ctx, execCtx, fmt.Errorf("attach container: %w", err))
	}
	defer attached.Close()
	stopAttach := context.AfterFunc(execCtx, attached.Close)
	defer stopAttach()

	if _, err := cli.ContainerStart(execCtx, id, client.ContainerStartOptions{}); err != nil {
		return RunOutcome{}, classifyRunErr(ctx, execCtx, fmt.Errorf("start container: %w", err))
	}

	if len(spec.Stdin) > 0 {
		go func() {
			_, _ = attached.Conn.Write(spec.Stdin)
			_ = attached.CloseWrite()
		}()
	}

	w := &chunkWriter{fn: onChunk}
	if _, err := stdcopy.StdCopy(w, w, attached.Reader); err != nil {
		if rerr := classifyRunErr(ctx, execCtx, err); rerr != nil {
			return RunOutcome{}, rerr
		}
	}
	if ctx.Err() != nil {
		return RunOutcome{}, ErrInterrupted
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return RunOutcome{}, ErrTimeout
	}

	code, err := containerExitCode(execCtx, cli, id)
	if err != nil {
		return RunOutcome{}, classifyRunErr(ctx, execCtx, err)
	}
	return RunOutcome{ExitCode: code}, nil
}

func (c *Client) runOnceWithBridgeRelay(parentCtx, execCtx context.Context, cli *client.Client, id string, spec RunSpec, onChunk func([]byte)) (RunOutcome, error) {
	if _, err := cli.ContainerStart(execCtx, id, client.ContainerStartOptions{}); err != nil {
		return RunOutcome{}, classifyRunErr(parentCtx, execCtx, fmt.Errorf("start container: %w", err))
	}
	relayConn, err := c.DialExec(execCtx, id, spec.BridgeRelay.HelperPath, "bridge-relay", spec.BridgeRelay.ListenAddr)
	if err != nil {
		return RunOutcome{}, classifyRunErr(parentCtx, execCtx, fmt.Errorf("start bridge relay: %w", err))
	}
	defer relayConn.Close()

	stopMagic := context.AfterFunc(execCtx, func() { _ = relayConn.Close() })
	_ = relayConn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var magic [4]byte
	_, rerr := io.ReadFull(relayConn, magic[:])
	stopMagic()
	_ = relayConn.SetReadDeadline(time.Time{})
	if rerr != nil || string(magic[:]) != "OBR1" {
		if rerr != nil {
			return RunOutcome{}, classifyRunErr(parentCtx, execCtx, fmt.Errorf("bridge relay handshake: %w", rerr))
		}
		return RunOutcome{}, EngineError{fmt.Errorf("unexpected bridge relay handshake %q", string(magic[:]))}
	}

	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 20 * time.Second
	sess, err := yamux.Server(relayConn, ycfg)
	if err != nil {
		return RunOutcome{}, EngineError{fmt.Errorf("bridge relay mux: %w", err)}
	}
	defer sess.Close()
	rctx, stopRelay := context.WithCancel(execCtx)
	defer stopRelay()
	go func() {
		stop := context.AfterFunc(rctx, func() { _ = sess.Close() })
		defer stop()
		for {
			stream, err := sess.AcceptStream()
			if err != nil {
				return
			}
			go spec.BridgeRelay.ServeConn(rctx, stream)
		}
	}()

	created, err := cli.ExecCreate(execCtx, id, client.ExecCreateOptions{
		AttachStdin:  len(spec.Stdin) > 0,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          spec.Entrypoint,
		Env:          spec.Env,
		WorkingDir:   spec.WorkingDir,
	})
	if err != nil {
		return RunOutcome{}, classifyRunErr(parentCtx, execCtx, fmt.Errorf("create rule exec: %w", err))
	}
	attached, err := cli.ExecAttach(execCtx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return RunOutcome{}, classifyRunErr(parentCtx, execCtx, fmt.Errorf("attach rule exec: %w", err))
	}
	defer attached.Close()
	stopAttach := context.AfterFunc(execCtx, attached.Close)
	defer stopAttach()

	if len(spec.Stdin) > 0 {
		go func() {
			_, _ = attached.Conn.Write(spec.Stdin)
			_ = attached.CloseWrite()
		}()
	}
	w := &chunkWriter{fn: onChunk}
	if _, err := stdcopy.StdCopy(w, w, attached.Reader); err != nil {
		if rerr := classifyRunErr(parentCtx, execCtx, err); rerr != nil {
			return RunOutcome{}, rerr
		}
	}
	if parentCtx.Err() != nil {
		return RunOutcome{}, ErrInterrupted
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return RunOutcome{}, ErrTimeout
	}
	res, err := cli.ExecInspect(execCtx, created.ID, client.ExecInspectOptions{})
	if err != nil {
		return RunOutcome{}, classifyRunErr(parentCtx, execCtx, err)
	}
	return RunOutcome{ExitCode: res.ExitCode}, nil
}

func classifyRunErr(parent, execCtx context.Context, err error) error {
	if parent.Err() != nil {
		return ErrInterrupted
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		return ErrTimeout
	}
	if err == nil || errors.Is(err, io.EOF) {
		return nil
	}
	return EngineError{err}
}

func containerExitCode(ctx context.Context, cli *client.Client, id string) (int, error) {
	wait := cli.ContainerWait(ctx, id, client.ContainerWaitOptions{Condition: container.WaitConditionNotRunning})
	select {
	case res := <-wait.Result:
		if res.Error != nil && res.Error.Message != "" {
			return -1, errors.New(res.Error.Message)
		}
		if res.StatusCode < 0 || res.StatusCode > 255 {
			return -1, fmt.Errorf("unexpected container exit code %d", res.StatusCode)
		}
		return int(res.StatusCode), nil
	case err := <-wait.Error:
		return -1, err
	case <-ctx.Done():
		return -1, ctx.Err()
	}
}

func ensureIsolatedNetwork(ctx context.Context, cli *client.Client, name, role string) error {
	if res, err := cli.NetworkInspect(ctx, name, client.NetworkInspectOptions{}); err == nil {
		if res.Network.Driver == "bridge" && res.Network.Options["com.docker.network.bridge.enable_icc"] == "false" {
			return nil
		}
		if len(res.Network.Containers) > 0 {
			return fmt.Errorf("docker network %q is active without bridge enable_icc=false", name)
		}
		if _, rerr := cli.NetworkRemove(ctx, name, client.NetworkRemoveOptions{}); rerr != nil && !cerrdefs.IsNotFound(rerr) {
			return fmt.Errorf("recreate misconfigured network %q: %w", name, rerr)
		}
	} else if !cerrdefs.IsNotFound(err) {
		return err
	}
	labels := map[string]string{}
	if role != "" {
		labels["ocellus.role"] = role
	}
	_, err := cli.NetworkCreate(ctx, name, client.NetworkCreateOptions{
		Driver:  "bridge",
		Options: map[string]string{"com.docker.network.bridge.enable_icc": "false"},
		Labels:  labels,
	})
	if cerrdefs.IsConflict(err) {
		return nil
	}
	return err
}

func buildRunConfigs(spec RunSpec) (*container.Config, *container.HostConfig, error) {
	lim := spec.Limits.normalized()
	withInit := true
	pids := lim.PidsLimit

	mounts := make([]mount.Mount, 0, len(spec.Binds))
	for _, b := range spec.Binds {
		mounts = append(mounts, mount.Mount{
			Type:     mount.TypeBind,
			Source:   b.Source,
			Target:   b.Target,
			ReadOnly: b.ReadOnly,
		})
	}

	var exposed network.PortSet
	var bindings network.PortMap
	if len(spec.Ports) > 0 {
		exposed = make(network.PortSet, len(spec.Ports))
		bindings = make(network.PortMap, len(spec.Ports))
		for _, pm := range spec.Ports {
			proto := strings.ToLower(strings.TrimSpace(pm.Protocol))
			if proto != "tcp" && proto != "udp" {
				return nil, nil, fmt.Errorf("unsupported port protocol %q", pm.Protocol)
			}
			if pm.ContainerPort < 1 || pm.ContainerPort > 65535 || pm.HostPort < 1 || pm.HostPort > 65535 {
				return nil, nil, fmt.Errorf("port mapping out of range: %d->%d/%s", pm.HostPort, pm.ContainerPort, proto)
			}
			p, err := network.ParsePort(strconv.Itoa(pm.ContainerPort) + "/" + proto)
			if err != nil {
				return nil, nil, err
			}
			exposed[p] = struct{}{}
			bindings[p] = append(bindings[p], network.PortBinding{HostPort: strconv.Itoa(pm.HostPort)})
		}
	}

	hasStdin := len(spec.Stdin) > 0
	cfg := &container.Config{
		Image:        spec.Image,
		Entrypoint:   spec.Entrypoint[:1],
		Cmd:          spec.Entrypoint[1:],
		WorkingDir:   spec.WorkingDir,
		Env:          spec.Env,
		Labels:       spec.Labels,
		ExposedPorts: exposed,
		AttachStdin:  hasStdin,
		OpenStdin:    hasStdin,
		StdinOnce:    hasStdin,
		AttachStdout: true,
		AttachStderr: true,
	}
	hostCfg := &container.HostConfig{
		Mounts:       mounts,
		PortBindings: bindings,
		Init:         &withInit,
		CapDrop:      []string{"ALL"},
		SecurityOpt:  []string{"no-new-privileges"},
		Resources: container.Resources{
			NanoCPUs:  lim.NanoCPUs,
			Memory:    lim.MemoryBytes,
			PidsLimit: &pids,
		},
	}
	if spec.Network != "" {
		hostCfg.NetworkMode = container.NetworkMode(spec.Network)
		// 屏蔽宿主机与云元数据魔术域名, 防止规则容器借宿主机别名触达本地管理面.
		hostCfg.ExtraHosts = []string{
			"host.docker.internal:127.0.0.1",
			"gateway.docker.internal:127.0.0.1",
			"metadata.google.internal:127.0.0.1",
		}
	}
	return cfg, hostCfg, nil
}

type chunkWriter struct {
	mu sync.Mutex
	fn func([]byte)
}

func (w *chunkWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if w.fn != nil {
		cp := make([]byte, len(p))
		copy(cp, p)
		w.mu.Lock()
		w.fn(cp)
		w.mu.Unlock()
	}
	return len(p), nil
}
