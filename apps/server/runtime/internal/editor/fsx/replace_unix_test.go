//go:build unix

package fsx

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// onlyEntries 要求目录里正好是这些名字 (写入用的临时文件没有留下).
func onlyEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	items, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, it := range items {
		got = append(got, it.Name())
	}
	sameList(t, "目录 "+dir+" 里的项", got, want...)
}

// 整份写入换上的是新文件: 权限沿用原文件的, 同目录里不留临时文件.
func TestWriteKeepsTheFileModeAndLeavesNoTempFile(t *testing.T) {
	root := tree(t, map[string]string{"bin/run.sh": "echo old\n", "bin/secret.txt": "old"})
	if err := os.Chmod(filepath.Join(root.Dir, "bin", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(root.Dir, "bin", "secret.txt"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := root.Write("bin/run.sh", "echo new\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := edit(root, "bin/secret.txt", "old", "new"); err != nil {
		t.Fatal(err)
	}
	for name, mode := range map[string]os.FileMode{"run.sh": 0o755, "secret.txt": 0o600} {
		st, err := os.Stat(filepath.Join(root.Dir, "bin", name))
		if err != nil || st.Mode().Perm() != mode {
			t.Fatalf("%s 的权限 = %v, want %v (%v)", name, st.Mode().Perm(), mode, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(root.Dir, "bin", "run.sh")); string(data) != "echo new\n" {
		t.Fatalf("run.sh = %q", data)
	}
	if data, _ := os.ReadFile(filepath.Join(root.Dir, "bin", "secret.txt")); string(data) != "new" {
		t.Fatalf("secret.txt = %q", data)
	}
	onlyEntries(t, filepath.Join(root.Dir, "bin"), "run.sh", "secret.txt")
}

// 写入从不替换符号链接本身: 经 Reach 解开之后写的是链接指向的文件 (工作空间外的与工作空间里的都是); 直接在根上经链接的写入被拒绝.
// 几种情况下链接都还是原来的链接.
func TestWritesNeverReplaceASymlink(t *testing.T) {
	outside := tree(t, map[string]string{"real.txt": "old"})
	link := filepath.Join(outside.Dir, "link.txt")
	if err := os.Symlink("real.txt", link); err != nil {
		t.Fatal(err)
	}
	root := tree(t, map[string]string{"in.txt": "in"})
	inLink := filepath.Join(root.Dir, "in-link.txt")
	if err := os.Symlink("in.txt", inLink); err != nil {
		t.Fatal(err)
	}
	at, err := root.Reach(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Root.Write(at.Rel, "new"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(outside.Dir, "real.txt")); string(data) != "new" {
		t.Fatalf("real.txt = %q", data)
	}
	if err := root.Write("in-link.txt", "x"); err == nil {
		t.Fatal("不经 Reach, 根上经符号链接的写入应被拒绝")
	}
	at, err = root.Reach("in-link.txt")
	if err != nil {
		t.Fatal(err)
	}
	if err := at.Root.Write(at.Rel, "via link"); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(root.Dir, "in.txt")); string(data) != "via link" {
		t.Fatalf("in.txt = %q", data)
	}
	for l, target := range map[string]string{link: "real.txt", inLink: "in.txt"} {
		if st, err := os.Lstat(l); err != nil || st.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("%s 不再是符号链接: %v", l, err)
		}
		if got, _ := os.Readlink(l); got != target {
			t.Fatalf("%s 指向 %q", l, got)
		}
	}
}

// Rewrite 读到的文件在算新内容期间被别处换掉: 报错, 不盖掉别处写下的内容, 临时文件删掉.
func TestRewriteRefusesWhenTheFileWasReplacedMeanwhile(t *testing.T) {
	root := tree(t, map[string]string{"a.txt": "A"})
	p := filepath.Join(root.Dir, "a.txt")
	err := root.Rewrite("a.txt", false, func(old []byte, _ bool) ([]byte, error) {
		other := filepath.Join(root.Dir, "other")
		if err := os.WriteFile(other, []byte("B"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(other, p); err != nil {
			t.Fatal(err)
		}
		return append(old, '!'), nil
	})
	if err == nil {
		t.Fatal("文件被换掉之后不该写入")
	}
	if data, _ := os.ReadFile(p); string(data) != "B" {
		t.Fatalf("a.txt = %q, 别处写下的内容被盖掉了", data)
	}
	onlyEntries(t, root.Dir, "a.txt")
}

// 写不成时原文件保持原样, 临时文件不留下; Rewrite 的 fn 报错时什么也不建.
func TestFailedWritesLeaveTheOriginalAlone(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	root := tree(t, map[string]string{"ro/a.txt": "keep"})
	dir := filepath.Join(root.Dir, "ro")
	if err := os.Chmod(dir, 0o555); err != nil { // 目录不可写: 建不出临时文件
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	if err := root.Write("ro/a.txt", "lost"); err == nil {
		t.Fatal("目录不可写时写入应失败")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(data) != "keep" {
		t.Fatalf("a.txt = %q", data)
	}
	onlyEntries(t, dir, "a.txt")

	err := root.Rewrite("new/b.txt", true, func([]byte, bool) ([]byte, error) { return nil, errors.New("no") })
	if err == nil {
		t.Fatal("fn 的错误应原样返回")
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "new", "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("fn 报错时不该建出文件: %v", err)
	}
}
