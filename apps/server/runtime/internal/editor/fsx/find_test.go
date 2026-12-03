package fsx

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Find: 相对路径里含有查询的文件, 文件名命中的在前, 同一档里最近改过的在前, 不分大小写; .git 与 node_modules 不进; 查询为空时是最近改过的.
func TestFindRanksNameMatchesThenRecency(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string, age time.Duration) {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		at := time.Now().Add(-age)
		if err := os.Chtimes(p, at, at); err != nil {
			t.Fatal(err)
		}
	}
	write("readme.md", 3*time.Hour)
	write("src/Report.go", 2*time.Hour)
	write("report/index.ts", time.Hour)
	write("node_modules/report/x.js", 0)
	write(".git/report", 0)
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := func(q string, limit int) []string {
		items, err := root.Find(context.Background(), q, limit, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.Path)
		}
		return out
	}
	if got := paths("REPORT", 10); len(got) != 2 || got[0] != "src/Report.go" || got[1] != "report/index.ts" {
		t.Fatalf("文件名命中的在前, 再是路径命中的: %v", got)
	}
	if got := paths("", 2); len(got) != 2 || got[0] != "report/index.ts" || got[1] != "src/Report.go" {
		t.Fatalf("查询为空时最近改过的在前, 至多 limit 个: %v", got)
	}
}

// Find 同 VS Code 的 ⌘P: 文件名开头的在含有的前面, 再是文件名里依次含有各个字的 (挨得紧的在前, 空格不算), 再是路径里的.
func TestFindMatchesCharactersInOrder(t *testing.T) {
	dir := t.TempDir()
	for _, rel := range []string{
		"ui/workspace-view.tsx",
		"ui/web-view-test.ts",
		"ui/view.ts",
		"ui/preview.ts",
		"lib/wv/tools.go",
		"notes.md",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	paths := func(q string) []string {
		items, err := root.Find(context.Background(), q, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			out = append(out, it.Path)
		}
		return out
	}
	if got := paths("view"); len(got) < 2 || got[0] != "ui/view.ts" || got[1] == "ui/view.ts" {
		t.Fatalf("文件名开头的排第一: %v", got)
	}
	got := paths("wvt")
	want := []string{"ui/web-view-test.ts", "ui/workspace-view.tsx", "lib/wv/tools.go"}
	if len(got) != len(want) {
		t.Fatalf("依次含有 w, v, t 的: %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("文件名里挨得紧的在前, 路径里的在后: %v", got)
		}
	}
	if got := paths("work view"); len(got) != 1 || got[0] != "ui/workspace-view.tsx" {
		t.Fatalf("空格不算: %v", got)
	}
}
