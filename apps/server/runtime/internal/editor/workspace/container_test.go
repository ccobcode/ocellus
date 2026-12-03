package workspace

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 沙箱模式下工作空间就是容器: 文件经容器里的 Ocellus 小程序读写, 看到的是容器里的文件系统 (/tmp 是容器的, 指到宿主机文件的符号链接在容器里
// 解开, 读不到宿主机的内容, 只读挂进来的目录写不进去); git 在容器里跑, 仓库的 hooks 照常运行. 要真的 docker 与 ocellus-sandbox 镜像,
// 以及编好的小程序 (make workspace-helper).
func TestSandboxedWorkspaceIsTheContainer(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	ctx := context.Background()
	dir, ro, outside := t.TempDir(), t.TempDir(), t.TempDir()
	for p, content := range map[string]string{
		filepath.Join(dir, "note.txt"):     "inside the workspace",
		filepath.Join(ro, "SKILL.md"):      "a skill",
		filepath.Join(outside, "host.txt"): "host only",
	} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join(outside, "host.txt"), filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	box, err := sandbox.New(sandbox.Config{Mode: sandbox.ModeDocker, Dir: dir, ReadOnlyDirs: []string{ro},
		Name: fmt.Sprintf("ocellus-workspace-files-test-%d", os.Getpid()), Image: "ocellus-sandbox:latest", DockerSocket: os.Getenv("AGENT_SANDBOX_DOCKER_SOCKET")})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = box.Remove(context.Background()) })
	root, err := fsx.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	ws := files(root, box)
	read := func(p string) (string, error) {
		at, err := ws.Reach(p)
		if err != nil {
			return "", err
		}
		text, _, err := at.Root.ReadAll(at.Rel)
		return text, err
	}
	if text, err := read("note.txt"); err != nil || text != "inside the workspace" {
		if err != nil && strings.Contains(err.Error(), "make workspace-helper") {
			t.Skip(err)
		}
		t.Fatalf("note.txt = %q, %v", text, err)
	}

	tmp := fmt.Sprintf("/tmp/ocellus-workspace-files-test-%d.txt", os.Getpid())
	at, err := ws.Reach(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Root.WriteFile(at.Rel, []byte("in the container")); err != nil {
		t.Fatalf("write %s: %v", tmp, err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Fatalf("%s should exist only in the container: %v", tmp, err)
	}
	if out, err := box.Exec(ctx, sandbox.Cmd{Args: []string{"cat", tmp}}); err != nil || string(out.Stdout) != "in the container" {
		t.Fatalf("cat in the container = %q, %v", out.Stdout, err)
	}

	if text, err := read("link.txt"); err == nil || strings.Contains(text, "host only") {
		t.Fatalf("a link to a host file must not reach it: %q, %v", text, err)
	}

	if text, err := read(filepath.Join(ro, "SKILL.md")); err != nil || text != "a skill" {
		t.Fatalf("read-only skill = %q, %v", text, err)
	}
	if at, err := ws.Reach(filepath.Join(ro, "new.md")); err == nil {
		if err := at.Root.WriteFile(at.Rel, []byte("x")); err == nil {
			t.Fatal("writing into a read-only directory should fail")
		}
	}

	git := func(args ...string) string {
		t.Helper()
		out, err := box.Exec(ctx, sandbox.Cmd{Args: append([]string{"git", "-C", dir}, args...)})
		if err != nil || out.ExitCode != 0 {
			t.Fatalf("git %v: %v %s%s", args, err, out.Stdout, out.Stderr)
		}
		return strings.TrimSpace(string(out.Stdout))
	}
	git("init", "-q")
	git("config", "user.email", "t@example.com")
	git("config", "user.name", "t")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nuname -s > \"$(git rev-parse --show-toplevel)/hook-ran\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	git("add", "note.txt")
	git("commit", "-q", "-m", "one")
	if ran, err := os.ReadFile(filepath.Join(dir, "hook-ran")); err != nil || strings.TrimSpace(string(ran)) != "Linux" {
		t.Fatalf("the pre-commit hook should run in the container: %q, %v", ran, err)
	}
}
