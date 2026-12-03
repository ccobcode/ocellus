//go:build unix

package fsx

import (
	"os"
	"path/filepath"
	"testing"
)

// Move / Delete 检查完路径之后, 动手之前, 路径上的目录被换成指向别处 (elsewhere) 的符号链接 (os.Root 允许根目录内的链接, 按路径操作的话
// 文件就移进了 elsewhere, 或者删掉了里面的文件): 句柄相对的 renameat / unlinkat 逐级不跟随地打开父目录, 换进来的链接直接失败.
func TestMoveAndDeleteIgnoreADirectorySwappedForASymlinkAfterTheCheck(t *testing.T) {
	setup := func(t *testing.T) *Root {
		root := newRoot(t)
		hooks := filepath.Join(root.Dir, "elsewhere")
		if err := os.MkdirAll(hooks, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(hooks, "victim"), []byte("hook\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(root.Dir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root.Dir, "sub", "victim"), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		afterWriteCheck = func() { // 检查通过之后, sub 被换成指向 elsewhere 的链接
			_ = os.Rename(filepath.Join(root.Dir, "sub"), filepath.Join(root.Dir, "sub.real"))
			_ = os.Symlink("elsewhere", filepath.Join(root.Dir, "sub"))
		}
		t.Cleanup(func() { afterWriteCheck = nil })
		return root
	}
	t.Run("Move", func(t *testing.T) {
		root := setup(t)
		if err := root.Move("a.txt", "sub/planted"); err == nil {
			t.Error("路径在检查之后被换成链接, Move 应失败")
		}
		if _, err := os.Lstat(filepath.Join(root.Dir, "elsewhere", "planted")); err == nil {
			t.Fatal("文件被移进了 elsewhere")
		}
		if _, err := os.Stat(filepath.Join(root.Dir, "a.txt")); err != nil {
			t.Fatalf("源文件应原样留着: %v", err)
		}
	})
	t.Run("Delete", func(t *testing.T) {
		root := setup(t)
		if err := root.Delete("sub/victim"); err == nil {
			t.Error("路径在检查之后被换成链接, Delete 应失败")
		}
		if b, err := os.ReadFile(filepath.Join(root.Dir, "elsewhere", "victim")); err != nil || string(b) != "hook\n" {
			t.Fatalf("elsewhere 里的文件被删了: %q, %v", b, err)
		}
	})
}

// 句柄相对的 Delete 要把目录清空 (含子目录), 并且不顺着里面的符号链接删到别处.
func TestDeleteRemovesATreeButNeverFollowsLinksInsideIt(t *testing.T) {
	root := newRoot(t)
	outside := filepath.Join(root.Dir, "keep")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "f.txt"), []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root.Dir, "tree", "a", "b")
	if err := os.MkdirAll(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(tree, "x"), []byte("x"), 0o644)
	if err := os.Symlink(outside, filepath.Join(root.Dir, "tree", "a", "link")); err != nil {
		t.Fatal(err)
	}
	if err := root.Delete("tree"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "tree")); err == nil {
		t.Fatal("tree 应已删除")
	}
	if b, err := os.ReadFile(filepath.Join(outside, "f.txt")); err != nil || string(b) != "keep\n" {
		t.Fatalf("链接指向的目录不该被动: %q, %v", b, err)
	}
	if err := root.Delete("tree"); err != nil { // 不存在不算错
		t.Fatalf("重复删除: %v", err)
	}
}
