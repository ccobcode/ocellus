package sandbox

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// local 模式的终端: 宿主机上的登录 shell, 在工作空间目录里; 能输入, 能调整大小, 关掉时结束 shell.
func TestLocalTerminal(t *testing.T) {
	dir := t.TempDir()
	b, err := New(Config{Mode: ModeLocal, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	term, err := b.Terminal(context.Background(), 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	if err := term.Resize(100, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := term.Write([]byte("pwd; stty size; echo done-$((40+2))\n")); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	deadline := time.Now().Add(10 * time.Second)
	buf := make([]byte, 4096)
	for !strings.Contains(out.String(), "done-42") && time.Now().Before(deadline) {
		n, err := term.Read(buf)
		out.Write(buf[:n])
		if err != nil {
			break
		}
	}
	got := out.String()
	if !strings.Contains(got, "done-42") || !strings.Contains(got, "30 100") || !strings.Contains(got, filepath.Base(dir)) {
		t.Fatalf("终端输出: %q", got)
	}
	done := make(chan int, 1)
	go func() { done <- term.Close() }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("关掉终端应结束 shell")
	}
	if !b.gate.TryLock() {
		t.Fatal("关掉之后不再占着工作空间")
	}
	b.gate.Unlock()
}
