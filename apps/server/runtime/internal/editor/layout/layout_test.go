package layout

import (
	"os"
	"path/filepath"
	"testing"
)

// 工作空间目录头一次建出来时补齐全部子目录与空的记忆索引, 没选目录时另有工作目录 files/ 与它的 .gitignore; 再来一次不动已有的文件,
// 只补删掉的目录.
func TestEnsureLayoutBuildsTheWorkspaceDirectoryAndKeepsExistingFiles(t *testing.T) {
	for _, managed := range []bool{false, true} {
		dir := filepath.Join(t.TempDir(), "workspaces", "9")
		fresh, err := EnsureLayout(dir, managed)
		if err != nil || !fresh {
			t.Fatalf("first initialization, managed=%v: %v %v", managed, fresh, err)
		}
		for _, name := range []string{Memory, Skills, MCP, Shells, Fetch, Uploads, Media} {
			if info, err := os.Stat(filepath.Join(dir, name)); err != nil || !info.IsDir() {
				t.Fatalf("%s: %v", name, err)
			}
		}
		index := filepath.Join(dir, Memory, MemoryIndex)
		if data, err := os.ReadFile(index); err != nil || len(data) != 0 {
			t.Fatalf("workspace memory index not seeded empty: %q %v", data, err)
		}
		ignore := filepath.Join(dir, Files, ".gitignore")
		if _, err := os.Stat(filepath.Join(dir, Files)); managed != (err == nil) {
			t.Fatalf("working directory files/ exists = %v, want %v", err == nil, managed)
		}
		keep := []string{filepath.Join(dir, SkillsSeeded), index}
		if managed {
			keep = append(keep, ignore)
		}
		for _, name := range keep {
			if err := os.WriteFile(name, []byte("keep"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Remove(filepath.Join(dir, Fetch)); err != nil {
			t.Fatal(err)
		}
		fresh, err = EnsureLayout(dir, managed)
		if err != nil || fresh {
			t.Fatalf("repeat initialization: %v %v", fresh, err)
		}
		for _, name := range keep {
			if data, err := os.ReadFile(name); err != nil || string(data) != "keep" {
				t.Fatalf("existing file %s changed: %q %v", name, data, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, Fetch)); err != nil {
			t.Fatal(err)
		}
	}
}

// 子目录是指向别处的符号链接时不顺着它往外建.
func TestEnsureLayoutDoesNotFollowSymlinksOutOfTheWorkspaceDirectory(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(dir, Memory)); err != nil {
		t.Skip(err)
	}
	if _, err := EnsureLayout(dir, false); err == nil {
		t.Fatal("initialization followed a symlink out of the workspace directory")
	}
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != 0 {
		t.Fatalf("outside directory changed: %v %v", entries, err)
	}
}
