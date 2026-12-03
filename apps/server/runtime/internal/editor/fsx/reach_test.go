package fsx

import (
	"os"
	"path/filepath"
	"testing"
)

// Reach 先解开符号链接再定落在哪: 经工作空间里的链接到工作空间里的, 用工作空间的根与解开之后的根相对路径, 能写;
// 指到外面的按外面的绝对路径用; 外面经链接回到工作空间里的, 也用工作空间的根.
func TestReachPlacesPathsByWhereTheirLinksLead(t *testing.T) {
	root := newRoot(t)
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "note.txt"), []byte("outside"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(root.Dir, "alias"):    "sub",
		filepath.Join(root.Dir, "ext"):      other,
		filepath.Join(other, "back"):        root.Dir,
		filepath.Join(root.Dir, "inner.go"): filepath.Join("sub", "b.go"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	for in, want := range map[string]Spot{
		"alias/b.go":                          {Root: root, Rel: "sub/b.go", Label: "sub/b.go"},
		"inner.go":                            {Root: root, Rel: "sub/b.go", Label: "sub/b.go"},
		"alias/new.txt":                       {Root: root, Rel: "sub/new.txt", Label: "sub/new.txt"},
		filepath.Join(other, "back", "a.txt"): {Root: root, Rel: "a.txt", Label: "a.txt"},
	} {
		at, err := root.Reach(in)
		if err != nil || at.Root != want.Root || at.Rel != want.Rel || at.Label != want.Label {
			t.Errorf("Reach(%q) = %+v, %v, 想要 %+v", in, at, err, want)
		}
	}
	at, err := root.Reach("alias/new.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Root.Write(at.Rel, "via link"); err != nil {
		t.Fatalf("经指向工作空间里的链接写: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root.Dir, "sub", "new.txt")); string(b) != "via link" {
		t.Fatalf("sub/new.txt = %q", b)
	}
	at, err = root.Reach("ext/note.txt")
	if err != nil || at.Label != filepath.ToSlash(filepath.Join(other, "note.txt")) {
		t.Fatalf("指到外面的链接按外面的绝对路径用: %+v, %v", at, err)
	}
	if err := at.Root.Write(at.Rel, "changed"); err != nil {
		t.Fatalf("本机模式下外面的文件照系统权限可写: %v", err)
	}
}
