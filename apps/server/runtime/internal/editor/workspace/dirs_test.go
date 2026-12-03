package workspace

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// chosenDir 在临时目录里造一个用户自己的目录 (里面已有文件与子目录), 当作新建工作空间时选的目录.
func chosenDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "my-project")
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "src", "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 新建时选了目录的工作空间: 工作目录就是它, 文件工具与沙箱都在里面; Ocellus 不往里写任何东西, 自己的东西都在工作空间目录 (Root/<id>) 里,
// 那里没有 files/; 工作空间目录头一次建出来时种一次.
func TestAChosenDirectoryIsTheWorkingDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspaces")
	dir := chosenDir(t)
	p := &Provider{Root: root, Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	p.External.SetWorkspace(7, dir)
	seeded := 0
	p.Seed = func(int64, string) { seeded++ }

	if p.Dir(7) != dir || p.OcellusDir(7) != filepath.Join(root, "7") || p.ManagedDir(7) != filepath.Join(root, "7", layout.Files) {
		t.Fatalf("Dir %q, OcellusDir %q, ManagedDir %q", p.Dir(7), p.OcellusDir(7), p.ManagedDir(7))
	}
	before, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	files, err := p.Files(context.Background(), 7, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := files.ReadAll("src/main.go"); err != nil {
		t.Fatalf("文件区应当看到用户目录里的文件: %v", err)
	}
	if after, err := os.ReadDir(dir); err != nil || len(after) != len(before) {
		t.Fatalf("Ocellus 不往选的目录里写东西: %v %v", after, err)
	}
	if _, err := os.Stat(filepath.Join(root, "7", layout.Memory, layout.MemoryIndex)); err != nil {
		t.Fatalf("工作空间目录要建出来: %v", err)
	}
	if _, err := os.Stat(p.ManagedDir(7)); !os.IsNotExist(err) {
		t.Fatalf("选了目录的工作空间没有 files/: %v", err)
	}
	if _, err := p.Files(context.Background(), 7, true); err != nil {
		t.Fatal(err)
	}
	if seeded != 1 {
		t.Fatalf("工作空间目录头一次建出来时种一次, 之后不再种: %d", seeded)
	}
	if ids, err := p.IDs(); err != nil || len(ids) != 1 || ids[0] != 7 {
		t.Fatalf("IDs 列出工作空间目录: %v %v", ids, err)
	}
	p.mu.Lock()
	box, err := p.box(7)
	p.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if res := box.Run(context.Background(), sandbox.Exec{Command: "pwd -P", Out: &out}); res.Err != nil || res.ExitCode != 0 {
		t.Fatalf("pwd: %+v %s", res, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if want, _ := filepath.EvalSymlinks(dir); lines[len(lines)-1] != want {
		t.Fatalf("沙箱用的是选的目录: %q, 要 %q", out.String(), want)
	}
}

// 选的目录不在了: 报错, 不替用户建出来.
func TestAMissingChosenDirectoryIsAnError(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "moved-away")
	p := &Provider{Root: filepath.Join(t.TempDir(), "workspaces")}
	p.External.SetWorkspace(7, dir)
	if _, err := p.Files(context.Background(), 7, true); err == nil {
		t.Fatal("选的目录不在了应当报错")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("不替用户建出选的目录: %v", err)
	}
}

// 删除工作空间: 选的目录只解除关联, 原样留着; 交给 discard 的是工作空间目录 (Root/<id>).
func TestRemovingAWorkspaceKeepsItsChosenDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "workspaces")
	dir := chosenDir(t)
	p := &Provider{Root: root}
	p.External.SetWorkspace(7, dir)
	if _, err := p.Files(context.Background(), 7, true); err != nil {
		t.Fatal(err)
	}
	var discarded []string
	discard := func(path string) error { discarded = append(discarded, path); return os.RemoveAll(path) }

	if err := p.Remove(context.Background(), 7, discard); err != nil {
		t.Fatal(err)
	}
	if len(discarded) != 1 || discarded[0] != filepath.Join(root, "7") {
		t.Fatalf("交给 discard 的是工作空间目录: %v", discarded)
	}
	if _, err := os.Stat(filepath.Join(dir, "src", "main.go")); err != nil {
		t.Fatalf("选的目录与里面的文件原样: %v", err)
	}
	discarded = nil

	if err := p.Remove(context.Background(), 8, discard); err != nil {
		t.Fatal(err)
	}
	if len(discarded) != 1 || discarded[0] != filepath.Join(root, "8") {
		t.Fatalf("没选目录的工作空间同样交给 discard 工作空间目录: %v", discarded)
	}
}

// 不打开工作空间时给模型的路径 (Provider.OcellusPath) 与打开之后的 (Workspace.OcellusPath) 是同一个: 工作空间目录 (沙箱挂载的那个写法) 下的绝对路径.
func TestTheOcellusPathIsTheSameWithoutOpeningTheWorkspace(t *testing.T) {
	p := &Provider{Root: filepath.Join(t.TempDir(), "workspaces"), Sandbox: fixedSandbox(sandbox.ModeLocal, "", "")}
	ws, err := p.Open(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(p.OcellusDir(7), layout.Shells, "1.output")
	if got := ws.OcellusPath(layout.Shells + "/1.output"); got != want {
		t.Fatalf("Workspace.OcellusPath = %q, want %q", got, want)
	}
	if got := p.OcellusPath(7, layout.Shells+"/1.output"); got != want {
		t.Fatalf("Provider.OcellusPath = %q, want %q", got, want)
	}
}
