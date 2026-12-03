//go:build unix

package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 命名管道相关的用例: syscall.Mkfifo 只有 unix 上有, 单独放一个文件加构建约束 (windows 上整个测试包才编得过).

// 命名管道不是普通文件: 读它会一直阻塞, 搜索必须跳过.
func TestGrepSkipsNonRegularFiles(t *testing.T) {
	root := newRoot(t)
	if err := syscall.Mkfifo(filepath.Join(root.Dir, "pipe"), 0o644); err != nil {
		t.Skip("无法创建命名管道:", err)
	}
	done := make(chan []hit, 1)
	go func() { h, _, _ := grepHits(root, bg, "hello", "", "", false); done <- h }()
	select {
	case hits := <-done:
		if len(hits) != 1 || hits[0].Path != "a.txt" {
			t.Fatalf("hits = %+v", hits)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Grep 被命名管道卡住了")
	}
}

// 容器里可以造命名管道: 往管道写 (或读它) 会让宿主机上的协程永久阻塞, 每次泄漏一个线程. 类型必须按打开之后的句柄判断,
// 并且非阻塞地打开 —— 不能先 Stat 再按路径重新打开 (中间可以被换掉).
func TestFileToolsNeverBlockOnNamedPipes(t *testing.T) {
	root := newRoot(t)
	if err := syscall.Mkfifo(filepath.Join(root.Dir, "pipe"), 0o644); err != nil {
		t.Skip("无法创建命名管道:", err)
	}
	within := func(what string, fn func() error) {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- fn() }()
		select {
		case err := <-done:
			if err == nil {
				t.Fatalf("%s: 对命名管道应报错", what)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s 被命名管道卡住了", what)
		}
	}
	within("Write", func() error { return root.Write("pipe", "x") })
	within("Edit", func() error { _, err := edit(root, "pipe", "a", "b"); return err })
	within("Read", func() error { _, _, err := root.Read("pipe", 0, 0, 0); return err })
	within("ReadAll", func() error { _, _, err := root.ReadAll("pipe"); return err })
	// 普通文件的读写不受影响.
	if err := root.Write("sub/ok.txt", "one\n"); err != nil {
		t.Fatal(err)
	}
	if err := root.Write("sub/ok.txt", "two\n"); err != nil { // 覆盖写要先截断
		t.Fatal(err)
	}
	if out, _, err := root.Read("sub/ok.txt", 0, 0, 0); err != nil || strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Fatalf("覆盖写: %q, %v", out, err)
	}
}

// 遍历目录时目录被换成命名管道: 打开必须立即失败, 不能卡住 (fs.WalkDir 打开目录是阻塞的; 每次泄漏一个线程, 线程用完进程就崩溃).
func TestDirectoryWalksNeverBlockOnANamedPipeInPlaceOfADirectory(t *testing.T) {
	root := newRoot(t)
	if err := syscall.Mkfifo(filepath.Join(root.Dir, "swapped"), 0o644); err != nil {
		t.Skip("无法创建命名管道:", err)
	}
	within := func(what string, fn func()) {
		t.Helper()
		done := make(chan struct{})
		go func() { fn(); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatalf("%s 被命名管道卡住了", what)
		}
	}
	within("List", func() {
		if _, err := root.List("swapped"); err == nil {
			t.Error("List 命名管道应报错")
		}
	})
	within("Glob 的起点", func() { _, _, _ = root.Glob(bg, "*", "swapped", false) })
	within("Grep 的起点", func() { _, _, _ = grepHits(root, bg, "x", "swapped", "", false) })
	within("整个树里有命名管道", func() {
		if hits, _, err := grepHits(root, bg, "hello", "", "", false); err != nil || len(hits) != 1 {
			t.Errorf("hits = %+v, %v", hits, err)
		}
		if files, _, err := root.Glob(bg, "*", "", false); err != nil || len(files) == 0 {
			t.Errorf("glob = %+v, %v", files, err)
		}
	})
}

// 目录在"列出来"与"打开它"之间被换掉 (容器里的进程随时能做): 换成命名管道, 打开必须立即失败而不是卡住 (O_DIRECTORY|O_NONBLOCK);
// 换成符号链接不跟随 (哪怕指向根目录内的另一个目录).
func TestADirectorySwappedMidWalkIsNeitherBlockedOnNorFollowed(t *testing.T) {
	root := newRoot(t)
	for _, d := range []string{"swap1", "swap2"} {
		if err := os.MkdirAll(filepath.Join(root.Dir, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root.Dir, d, "inner.txt"), []byte("needle\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rt, err := root.open()
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	var seen []string
	within(t, 5*time.Second, "遍历", func() {
		top, err := openTopDir(rt, ".")
		if err != nil {
			t.Fatal(err)
		}
		defer top.close()
		err = newScan(bg, rt).walk(top, ".", 0, func(d *dirHandle, p string, e fs.DirEntry) error {
			seen = append(seen, p)
			if !e.IsDir() {
				return nil
			}
			switch p { // 回调在打开这个目录之前, 这里换掉它
			case "swap1":
				_ = os.RemoveAll(filepath.Join(root.Dir, "swap1"))
				if err := syscall.Mkfifo(filepath.Join(root.Dir, "swap1"), 0o644); err != nil {
					t.Error("无法创建命名管道:", err)
				}
			case "swap2":
				_ = os.RemoveAll(filepath.Join(root.Dir, "swap2"))
				if err := os.Symlink("sub", filepath.Join(root.Dir, "swap2")); err != nil {
					t.Error(err)
				}
			}
			return nil
		})
		if err != nil {
			t.Error(err)
		}
	})
	for _, p := range seen {
		if strings.HasPrefix(p, "swap1/") || strings.HasPrefix(p, "swap2/") {
			t.Fatalf("进入了被换掉的目录: %v", seen)
		}
	}
}
