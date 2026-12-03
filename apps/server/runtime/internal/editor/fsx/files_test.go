package fsx

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 控制台文件区用的操作 (新建, 移动, 删除, 上传的写入, 原始内容): 和文件工具同一组防护 —— 路径限定在根目录内, 越界与符号链接逃逸一律拒绝.

func TestMkdirCreateMoveAndDelete(t *testing.T) {
	root := newRoot(t)
	if err := root.Mkdir("x/y/z"); err != nil { // 缺的父目录一并建出
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(root.Dir, "x", "y", "z")); err != nil || !st.IsDir() {
		t.Fatalf("目录没建出来: %v", err)
	}
	if err := root.Mkdir("x/y/z"); !errors.Is(err, ErrExist) {
		t.Fatalf("已存在的目录: %v", err)
	}
	if err := root.Mkdir("a.txt"); !errors.Is(err, ErrExist) {
		t.Fatalf("已存在的文件: %v", err)
	}

	if err := root.Create("x/new.txt"); err != nil {
		t.Fatal(err)
	}
	if err := root.Write("x/new.txt", "keep"); err != nil {
		t.Fatal(err)
	}
	if err := root.Create("x/new.txt"); !errors.Is(err, ErrExist) { // 新建不覆盖, 不动已有的内容
		t.Fatalf("已存在的文件: %v", err)
	}
	if err := root.Create("x"); !errors.Is(err, ErrExist) {
		t.Fatalf("已存在的目录: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root.Dir, "x", "new.txt")); string(b) != "keep" {
		t.Fatalf("已有的内容被动了: %q", b)
	}
	if err := root.Create("deep/er/file.txt"); err != nil {
		t.Fatalf("缺的父目录一并建出: %v", err)
	}

	if err := root.Move("x/new.txt", "x/y/moved.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "x", "new.txt")); !os.IsNotExist(err) {
		t.Fatal("移动之后源还在")
	}
	if b, _ := os.ReadFile(filepath.Join(root.Dir, "x", "y", "moved.txt")); string(b) != "keep" {
		t.Fatalf("移动的内容: %q", b)
	}
	if err := root.Move("a.txt", "x/y/moved.txt"); !errors.Is(err, ErrExist) { // 目标已存在不覆盖
		t.Fatalf("目标已存在: %v", err)
	}
	if err := root.Move("nope.txt", "z.txt"); !IsNotExist(err) {
		t.Fatalf("源不存在: %v", err)
	}
	if err := root.Move("sub", "renamed/sub"); err != nil { // 目录整个移走, 目标的父目录自动建
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "renamed", "sub", "b.go")); err != nil {
		t.Fatalf("目录里的内容跟着走: %v", err)
	}

	if err := root.Delete("x"); err != nil { // 目录连同里面的内容
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "x")); !os.IsNotExist(err) {
		t.Fatal("目录没删掉")
	}
	if err := root.Delete("x"); err != nil { // 不存在不算错
		t.Fatalf("重复删除: %v", err)
	}
	if err := root.Delete(""); err == nil {
		t.Fatal("不能删工作空间根目录")
	}
	if err := root.Delete("."); err == nil {
		t.Fatal("不能删工作空间根目录")
	}
}

func TestWriteFileAndReadBytes(t *testing.T) {
	root := newRoot(t)
	bin := []byte{0, 1, 2, 0xff, 0xfe, 'a'}
	if err := root.WriteFile("up/dir/blob.bin", bin); err != nil { // 缺的父目录一并建出
		t.Fatal(err)
	}
	got, err := root.ReadBytes("up/dir/blob.bin", MaxImage)
	if err != nil || !bytes.Equal(got, bin) {
		t.Fatalf("ReadBytes = %v, %v", got, err)
	}
	if _, err := root.ReadBytes("up/dir/blob.bin", 3); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("超过上限: %v", err)
	}
	if _, err := root.ReadBytes("up/dir", MaxImage); err == nil {
		t.Fatal("目录不能当文件读")
	}
	if _, err := root.ReadBytes("nope", MaxImage); !IsNotExist(err) {
		t.Fatalf("不存在: %v", err)
	}
	// 文本预览有自己的上限; 二进制的内容为空而大小不为 0.
	if text, size, err := root.ReadAll("up/dir/blob.bin"); err != nil || text != "" || size != int64(len(bin)) {
		t.Fatalf("二进制的预览: %q %d %v", text, size, err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "big.txt"), bytes.Repeat([]byte("a"), MaxPreview+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := root.ReadAll("big.txt"); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("超过预览上限: %v", err)
	}
}

// 越界的路径: .., 根外的绝对路径, 经 /workspace 或工作空间目录折回之后仍越界的, 一个都不能落到根目录外面. 每个操作都试.
func TestEveryFileOperationRejectsPathsOutsideTheRoot(t *testing.T) {
	root := newRoot(t)
	parent := filepath.Dir(root.Dir)
	marker := filepath.Join(parent, "outside-"+filepath.Base(root.Dir))
	if err := os.WriteFile(marker, []byte("untouched"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(marker) })
	rel := "../" + filepath.Base(marker)
	sibling := filepath.Join(parent, "other-"+filepath.Base(root.Dir)) + "/x.txt"
	for _, p := range []string{rel, "sub/../../" + filepath.Base(marker), "/etc/hostname", marker, "/" + filepath.Base(marker), "/workspace/../" + filepath.Base(marker), "..", "../", sibling, root.Dir + "/../" + filepath.Base(marker)} {
		ops := map[string]func() error{
			"Mkdir":     func() error { return root.Mkdir(p) },
			"Create":    func() error { return root.Create(p) },
			"WriteFile": func() error { return root.WriteFile(p, []byte("pwn")) },
			"Write":     func() error { return root.Write(p, "pwn") },
			"Move 源":    func() error { return root.Move(p, "stolen") },
			"Move 目标":   func() error { return root.Move("a.txt", p) },
			"Delete":    func() error { return root.Delete(p) },
			"ReadBytes": func() error { _, err := root.ReadBytes(p, MaxImage); return err },
			"ReadAll":   func() error { _, _, err := root.ReadAll(p); return err },
			"List":      func() error { _, err := root.List(p); return err },
			"Resolve":   func() error { _, err := root.Resolve(p); return err },
		}
		for name, op := range ops {
			if err := op(); err == nil {
				t.Errorf("%s(%q) 应被拒绝", name, p)
			}
		}
	}
	if b, err := os.ReadFile(marker); err != nil || string(b) != "untouched" {
		t.Fatalf("根目录外面的文件被动了: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "stolen")); err == nil {
		t.Fatal("外面的东西被移进来了")
	}
	if _, err := os.Stat(filepath.Join(root.Dir, "a.txt")); err != nil {
		t.Fatalf("源文件应原样留着: %v", err)
	}
}

// 工作空间里的符号链接 (容器里的 Bash 随便建) 不能让控制台的文件操作走出根目录: 经目录链接的写入, 新建, 移动, 删除一律失败, 外面的东西原封不动;
// 删除一个链接删的是链接本身.
func TestFileOperationsNeverFollowSymlinksOutOfTheRoot(t *testing.T) {
	root := newRoot(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root.Dir, "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secret, filepath.Join(root.Dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../"+filepath.Base(outside), filepath.Join(root.Dir, "rel")); err != nil {
		t.Fatal(err)
	}
	for name, op := range map[string]func() error{
		"Mkdir 经目录链接":      func() error { return root.Mkdir("dirlink/newdir") },
		"Mkdir 经相对链接":      func() error { return root.Mkdir("rel/newdir") },
		"Create 经目录链接":     func() error { return root.Create("dirlink/new.txt") },
		"WriteFile 经目录链接":  func() error { return root.WriteFile("dirlink/new.txt", []byte("pwn")) },
		"WriteFile 覆盖文件链接": func() error { return root.WriteFile("link.txt", []byte("pwn")) },
		"Move 目标经目录链接":     func() error { return root.Move("a.txt", "dirlink/planted") },
		"Move 源经目录链接":      func() error { return root.Move("dirlink/secret.txt", "stolen.txt") },
		"Delete 经目录链接":     func() error { return root.Delete("dirlink/secret.txt") },
		"Delete 经相对链接":     func() error { return root.Delete("rel/secret.txt") },
		"ReadBytes 经目录链接":  func() error { _, err := root.ReadBytes("dirlink/secret.txt", MaxImage); return err },
		"ReadBytes 文件链接":   func() error { _, err := root.ReadBytes("link.txt", MaxImage); return err },
		"ReadAll 经目录链接":    func() error { _, _, err := root.ReadAll("dirlink/secret.txt"); return err },
		"List 经目录链接":       func() error { _, err := root.List("dirlink"); return err },
	} {
		if err := op(); err == nil {
			t.Errorf("%s 应被拒绝", name)
		}
	}
	if b, _ := os.ReadFile(secret); string(b) != "TOP-SECRET" {
		t.Fatalf("外面的文件被改了: %q", b)
	}
	entries, _ := os.ReadDir(outside)
	if len(entries) != 1 {
		t.Fatalf("外面多出了东西: %v", entries)
	}
	for _, name := range []string{"stolen.txt", "planted"} {
		if _, err := os.Lstat(filepath.Join(root.Dir, name)); err == nil {
			t.Fatalf("%s 不该出现在根目录里", name)
		}
	}
	// 删除链接本身可以, 不碰它指向的东西.
	for _, name := range []string{"link.txt", "dirlink", "rel"} {
		if err := root.Delete(name); err != nil {
			t.Fatalf("应能删除链接 %s 本身: %v", name, err)
		}
		if _, err := os.Lstat(filepath.Join(root.Dir, name)); err == nil {
			t.Fatalf("链接 %s 没删掉", name)
		}
	}
	if b, _ := os.ReadFile(secret); string(b) != "TOP-SECRET" {
		t.Fatalf("删链接不该动它指向的文件: %q", b)
	}
}

// .git 同别的目录一样能写; 列目录照 VS Code 的 files.exclude 不显示它.
func TestGitDirectoryIsWritableAndHiddenFromListings(t *testing.T) {
	root := newRoot(t)
	if err := root.Mkdir(".git/hooks"); err != nil {
		t.Fatal(err)
	}
	if err := root.WriteFile(".git/config", []byte("[core]\n")); err != nil {
		t.Fatalf("写 .git/config: %v", err)
	}
	if _, err := edit(root, ".git/config", "core", "user"); err != nil {
		t.Fatalf("改 .git/config: %v", err)
	}
	if err := root.Move("a.txt", ".git/hooks/moved"); err != nil {
		t.Fatalf("移进 .git: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root.Dir, ".git", "config")); err != nil || string(b) != "[user]\n" {
		t.Fatalf(".git/config = %q, %v", b, err)
	}
	items, err := root.List("")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.Name == ".git" {
			t.Fatalf("List 列出了 %s", it.Name)
		}
	}
	if err := root.Delete(".git"); err != nil {
		t.Fatalf("删 .git: %v", err)
	}
}

// 路径的写法: 空串与 "." 是根目录, 前导的 "./" 与工作空间目录的绝对路径都折回根相对.
func TestPathsAreNormalisedInsideTheRoot(t *testing.T) {
	root := newRoot(t)
	for in, want := range map[string]string{
		"": ".", ".": ".", "./a.txt": "a.txt",
		"sub//b.go": "sub/b.go", "sub/./b.go": "sub/b.go",
		root.Dir: ".", root.Dir + "/a.txt": "a.txt", root.Dir + "/sub/../sub/b.go": "sub/b.go",
		filepath.ToSlash(root.Dir) + "/a.txt": "a.txt",
	} {
		if got, err := root.Resolve(in); err != nil || got != want {
			t.Errorf("Resolve(%q) = %q, %v, 想要 %q", in, got, err, want)
		}
	}
	if items, err := root.List(filepath.Join(root.Dir, "sub")); err != nil || len(items) != 1 || items[0].Path != "sub/b.go" {
		t.Fatalf("List: %+v, %v", items, err)
	}
	// 宿主机上的绝对路径直接读写改, 和根相对写法是同一个文件.
	if out, _, err := root.Read(filepath.Join(root.Dir, "a.txt"), 0, 0, 0); err != nil || !strings.Contains(out, "hello") {
		t.Fatalf("Read 宿主机绝对路径: %q, %v", out, err)
	}
	if err := root.WriteFile(filepath.Join(root.Dir, "sub", "c.txt"), []byte("c")); err != nil {
		t.Fatalf("WriteFile 宿主机绝对路径: %v", err)
	}
	if got, _, err := root.ReadAll("sub/c.txt"); err != nil || got != "c" {
		t.Fatalf("写进去的不是 sub/c.txt: %q, %v", got, err)
	}
}
