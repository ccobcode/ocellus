//go:build unix

package plugin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// 关闭到期没退出的插件时结束它的整个进程组: 插件派生的进程不留下.
func TestCloseEndsTheProcessesThePluginStarted(t *testing.T) {
	dir := t.TempDir()
	src := `
import readline from 'node:readline';
import { spawn } from 'node:child_process';
const child = spawn('sleep', ['60'], {stdio: 'ignore'});
const rl = readline.createInterface({input: process.stdin});
for await (const line of rl) {
  const req = JSON.parse(line);
  if (req.method === 'child') process.stdout.write(JSON.stringify({id: req.id, result: child.pid})+'\n');
}
setInterval(() => {}, 1000);
`
	if err := os.WriteFile(filepath.Join(dir, "plugin.js"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "parent", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	if err := p.call(context.Background(), "child", nil, nil, &pid); err != nil || pid <= 0 {
		t.Fatalf("child pid = %d, %v", pid, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	p.close()
	waitUntil(t, "the plugin's child process to end", func() bool { return errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) })
}
