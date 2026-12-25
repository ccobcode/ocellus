package sandbox

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"os"
	"os/exec"
	"runtime"
	"sync"
	"time"

	"github.com/creack/pty"

	"github.com/ccobcode/ocellus/runtime/procenv"
)

// Terminal 表示工作空间交互登录 shell（docker 容器或宿主机），关闭时回收 shell 及其派生进程。
type Terminal struct {
	io.ReadWriter
	resize func(cols, rows int) error
	close  func() int
	once   sync.Once
	code   int
}

func (t *Terminal) Resize(cols, rows int) error { return t.resize(cols, rows) }

// Close 幂等关闭终端并回收派生进程，返回退出码（不可用时为 -1）。
func (t *Terminal) Close() int {
	t.once.Do(func() { t.code = t.close() })
	return t.code
}

// Terminal 打开工作空间交互终端并持有 gate 读锁以阻止闲置停机。
func (b *Box) Terminal(ctx context.Context, cols, rows int) (*Terminal, error) {
	if b == nil {
		return nil, errors.New("the current workspace has no execution environment")
	}
	b.gate.RLock()
	b.touch()
	release := func() { b.touch(); b.gate.RUnlock() }
	var t *Terminal
	var err error
	if b.cfg.Mode == ModeDocker {
		t, err = b.dockerTerminal(ctx, cols, rows)
	} else {
		t, err = b.localTerminal(cols, rows)
	}
	if err != nil {
		release()
		return nil, err
	}
	if b.cfg.Changed != nil {
		t.ReadWriter = settlingReader{t.ReadWriter, &b.settle}
	}
	inner := t.close
	t.close = func() int {
		defer release()
		return inner()
	}
	return t, nil
}

func (b *Box) dockerTerminal(ctx context.Context, cols, rows int) (*Terminal, error) {
	if err := b.Ensure(ctx); err != nil {
		return nil, err
	}
	env, err := b.env(ctx)
	if err != nil {
		return nil, err
	}
	mark := "OCELLUS_TERMINAL=" + rand.Text() // 进程回收标记
	env = append([]string{"HOME=/root", "TERM=xterm-256color", "COLORTERM=truecolor"}, append(env, mark)...)
	rw, id, err := b.api.interactive(ctx, b.cfg.Name, []string{dockerShell, "-l"}, env, cols, rows)
	if err != nil {
		return nil, err
	}
	return &Terminal{
		ReadWriter: rw,
		resize: func(cols, rows int) error {
			c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			return b.api.resizeExec(c, id, cols, rows)
		},
		close: func() int {
			rw.Close()
			c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			_ = b.Reap(c, mark) // 按标记回收 shell 与后台/nohup 派生进程
			code, err := b.api.execExit(c, id)
			if err != nil {
				return -1
			}
			return code
		},
	}, nil
}

func (b *Box) localTerminal(cols, rows int) (*Terminal, error) {
	if runtime.GOOS == "windows" {
		return nil, errors.New("local mode on Windows has no terminal (pseudo-terminals exist only on Unix): switch to docker mode, or run commands with the Bash tool")
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
		if p, err := exec.LookPath("bash"); err == nil {
			shell = p
		}
	}
	env, err := b.env(context.Background())
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(shell, "-l")
	cmd.Dir = b.cfg.Dir
	cmd.Env = append(os.Environ(), append(env, "TERM=xterm-256color", "COLORTERM=truecolor")...)
	f, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		return nil, err
	}
	done := make(chan int, 1)
	go func() {
		err := cmd.Wait()
		var ee *exec.ExitError
		switch {
		case err == nil:
			done <- 0
		case errors.As(err, &ee):
			done <- ee.ExitCode()
		default:
			done <- -1
		}
	}()
	return &Terminal{
		ReadWriter: f,
		resize: func(cols, rows int) error {
			return pty.Setsize(f, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
		},
		close: func() int {
			procenv.KillGroup(cmd.Process.Pid) // pty 启动的 shell 为会话首进程，整组回收前台作业
			f.Close()
			select {
			case code := <-done:
				return code
			case <-time.After(killGrace):
				return -1
			}
		},
	}, nil
}
