package sandbox

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

// Cmd 描述直接执行的程序（不经 shell）；Dir 为空时使用工作空间默认目录。
type Cmd struct {
	Args  []string
	Dir   string
	Env   []string
	Stdin io.Reader
}

type Output struct {
	Stdout, Stderr []byte
	ExitCode       int
}

var ErrNoProgram = errors.New("program not found")

// Exec 在执行环境内直接运行程序（非零退出记入 ExitCode，缺失程序返回 ErrNoProgram）。
func (b *Box) Exec(ctx context.Context, c Cmd) (Output, error) {
	if b == nil {
		return Output{ExitCode: -1}, errors.New("the current workspace has no execution environment")
	}
	if len(c.Args) == 0 {
		return Output{ExitCode: -1}, errors.New("no program to run")
	}
	b.gate.RLock()
	defer b.gate.RUnlock()
	b.touch()
	defer b.touch()
	dir := c.Dir
	if dir == "" {
		dir = b.cfg.Dir
	}
	env, err := b.env(ctx)
	if err != nil {
		return Output{ExitCode: -1}, err
	}
	env = append(env, c.Env...)
	if b.cfg.Mode == ModeDocker {
		var stdout, stderr bytes.Buffer
		if err := b.Ensure(ctx); err != nil {
			return Output{ExitCode: -1}, err
		}
		code, err := b.api.run(ctx, b.cfg.Name, c.Args, env, WorkspaceMountPath(dir), c.Stdin, &stdout, &stderr)
		out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: code}
		if err != nil {
			return out, err
		}
		// 容器运行时缺失程序返回 126/127 与 executable file not found
		if (code == 126 || code == 127) && strings.Contains(string(out.Stdout)+string(out.Stderr), "executable file not found") {
			return out, fmt.Errorf("%s: %w", c.Args[0], ErrNoProgram)
		}
		return out, nil
	}
	return Host(ctx, Cmd{Args: c.Args, Dir: dir, Env: env, Stdin: c.Stdin})
}

// Host 在宿主机直接运行程序并继承当前进程环境。
func Host(ctx context.Context, c Cmd) (Output, error) {
	if len(c.Args) == 0 {
		return Output{ExitCode: -1}, errors.New("no program to run")
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.Stdin, &stdout, &stderr
	cmd.WaitDelay = killGrace
	err := cmd.Run()
	out := Output{Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out, nil
	case errors.As(err, &exit):
		out.ExitCode = exit.ExitCode()
		return out, nil
	case errors.Is(err, exec.ErrNotFound):
		out.ExitCode = -1
		return out, fmt.Errorf("%s: %w", c.Args[0], ErrNoProgram)
	}
	out.ExitCode = -1
	return out, err
}

// Workdir 返回默认工作目录在执行环境内的挂载路径。
func (b *Box) Workdir() string { return WorkspaceMountPath(b.cfg.Dir) }

func (b *Box) Docker() bool { return b != nil && b.cfg.Mode == ModeDocker }

// Helper 在 Docker 沙箱内经辅助程序（cmd/ocellus-workspace）处理请求；首次调用或容器缺失时自动安装。
func (b *Box) Helper(ctx context.Context, in []byte) ([]byte, error) {
	if !b.Docker() {
		return nil, errors.New("the workspace helper runs only in a docker sandbox")
	}
	out, err := b.helper(ctx, in)
	if errors.Is(err, ErrNoProgram) {
		b.helperRun.Store("")
		out, err = b.helper(ctx, in)
	}
	if err != nil {
		return nil, err
	}
	if out.ExitCode != 0 {
		return nil, fmt.Errorf("the workspace helper failed (exit %d): %s", out.ExitCode, strings.TrimSpace(string(out.Stderr)))
	}
	return out.Stdout, nil
}

func (b *Box) helper(ctx context.Context, in []byte) (Output, error) {
	if err := b.Ensure(ctx); err != nil {
		return Output{ExitCode: -1}, err
	}
	if err := b.installHelper(ctx); err != nil {
		return Output{ExitCode: -1}, err
	}
	return b.Exec(ctx, Cmd{Args: []string{helperPath}, Stdin: bytes.NewReader(in)})
}

// installHelper 向当前运行实例的容器写入辅助程序（每次启动重写）；容器内辅助程序仅以容器自身权限运行（文件 RPC 与网桥中继）。
func (b *Box) installHelper(ctx context.Context) error {
	run := b.run.Load()
	if b.helperRun.Load() == run {
		return nil
	}
	b.install.Lock()
	defer b.install.Unlock()
	if b.helperRun.Load() == run {
		return nil
	}
	if err := b.api.install(ctx, b.cfg.Name, b.cfg.Image); err != nil {
		return err
	}
	b.helperRun.Store(run)
	return nil
}
