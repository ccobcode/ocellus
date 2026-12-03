//go:build unix

package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// DirFS 照 fs.FS 读目录 (项目一级的 Skill 这样读工作空间): 普通文件与目录照常读; 指出目录的符号链接 (连同中间的目录本身是链接)
// 读不到外面, 指向目录里的链接照常; 命名管道不打开, 不会卡住; 目录不存在时什么也读不到.
func TestDirFSStaysInsideTheDirectory(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret"), []byte("机密"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(".ocellus/skills/a/SKILL.md", "正文")
	write(".ocellus/skills/a/references/guide.md", "指南")
	for link, target := range map[string]string{
		".ocellus/skills/a/leak":   filepath.Join(outside, "secret"),
		".ocellus/skills/out":      outside,
		".ocellus/skills/a/inside": "references/guide.md",
	} {
		if err := os.Symlink(target, filepath.Join(dir, filepath.FromSlash(link))); err != nil {
			t.Fatal(err)
		}
	}
	fsys := DirFS(dir)
	if got, err := fs.ReadFile(fsys, ".ocellus/skills/a/references/guide.md"); err != nil || string(got) != "指南" {
		t.Fatalf("普通文件: %q %v", got, err)
	}
	if got, err := fs.ReadFile(fsys, ".ocellus/skills/a/inside"); err != nil || string(got) != "指南" {
		t.Fatalf("指向目录里的链接: %q %v", got, err)
	}
	if matches, err := fs.Glob(fsys, ".ocellus/skills/*/SKILL.md"); err != nil || len(matches) != 1 || matches[0] != ".ocellus/skills/a/SKILL.md" {
		t.Fatalf("Glob: %v %v", matches, err)
	}
	for _, name := range []string{".ocellus/skills/a/leak", ".ocellus/skills/out/secret", "../secret", "/etc/passwd"} {
		if got, err := fs.ReadFile(fsys, name); err == nil {
			t.Errorf("%s 不该读到目录外面: %q", name, got)
		}
	}
	// 中间的目录本身是指向外面的链接也出不去
	if err := os.Symlink(outside, filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}
	if got, err := fs.ReadFile(fsys, "linked/secret"); err == nil {
		t.Errorf("中间的目录是指向外面的链接: %q", got)
	}
	if _, err := fs.ReadFile(DirFS(filepath.Join(dir, "missing")), "anything"); err == nil {
		t.Error("目录不存在时什么也读不到")
	}

	if err := syscall.Mkfifo(filepath.Join(dir, ".ocellus/skills/a/pipe"), 0o644); err != nil {
		t.Skip("无法创建命名管道:", err)
	}
	done := make(chan error, 1)
	go func() { _, err := fs.ReadFile(fsys, ".ocellus/skills/a/pipe"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("命名管道不是普通文件, 应报错")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("读命名管道卡住了")
	}
}
