package checkpoint

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// gitDirs 是放在 root 下的影子仓库 (<id>.git).
func gitDirs(root string) func(int64) string {
	return func(id int64) string { return filepath.Join(root, fmt.Sprintf("%d.git", id)) }
}

func read(dir, name string) string {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// 快照, 恢复与撤销恢复: 改过的写回, 后来新建的删掉, .gitignore 里的不动; 没有变化时不新建快照. 影子仓库的目录事先建好是空的也行.
func TestSnapshotAndRestore(t *testing.T) {
	if !Available() {
		t.Skip("没有 git")
	}
	root := t.TempDir()
	ws := filepath.Join(root, "1")
	s := &Store{GitDir: gitDirs(filepath.Join(root, ".checkpoints")), Dir: func(int64) string { return ws }}
	if err := os.MkdirAll(s.GitDir(1), 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	write(t, ws, ".gitignore", "secret.txt\n")
	write(t, ws, "a.txt", "v1")
	write(t, ws, "secret.txt", "s1")
	first, err := s.Snapshot(ctx, 1, "start")
	if err != nil {
		t.Fatal(err)
	}
	if again, _ := s.Snapshot(ctx, 1, "again"); again != first {
		t.Fatalf("没有变化时返回上一个快照: %s != %s", again, first)
	}
	write(t, ws, "a.txt", "v2")
	write(t, ws, "dir/new.txt", "new")
	write(t, ws, "secret.txt", "s2")
	changed, err := s.Changed(ctx, 1, first, "", 10)
	if err != nil || strings.Join(changed, ";") != "M\ta.txt;A\tdir/new.txt" {
		t.Fatalf("改动: %q %v", changed, err)
	}
	backup, err := s.Restore(ctx, 1, first)
	if err != nil {
		t.Fatal(err)
	}
	if read(ws, "a.txt") != "v1" || read(ws, "dir/new.txt") != "<missing>" || read(ws, "secret.txt") != "s2" {
		t.Fatalf("恢复之后: a=%q new=%q secret=%q", read(ws, "a.txt"), read(ws, "dir/new.txt"), read(ws, "secret.txt"))
	}
	if _, err := s.Restore(ctx, 1, backup); err != nil {
		t.Fatal(err)
	}
	if read(ws, "a.txt") != "v2" || read(ws, "dir/new.txt") != "new" {
		t.Fatal("撤销恢复: 回到恢复之前的样子")
	}
	if _, err := s.Restore(ctx, 1, strings.Repeat("0", 40)); err != ErrNotFound {
		t.Fatalf("没有这个检查点: %v", err)
	}
}

// 新工作空间的第一轮: 目录还没建. 有 Ensure 时先建目录再打快照 (空树), 之后写进来的文件能恢复回"什么都没有"; 没有 Ensure 时报错.
func TestSnapshotEnsuresAMissingWorkspaceDir(t *testing.T) {
	if !Available() {
		t.Skip("没有 git")
	}
	root := t.TempDir()
	ws := filepath.Join(root, "10")
	ctx := context.Background()
	bare := &Store{GitDir: gitDirs(filepath.Join(root, ".checkpoints-bare")), Dir: func(int64) string { return ws }}
	if _, err := bare.Snapshot(ctx, 10, "start"); !os.IsNotExist(err) {
		t.Fatalf("没有 Ensure 时目录不存在应报不存在, 得到 %v", err)
	}
	ensured := 0
	s := &Store{GitDir: gitDirs(filepath.Join(root, ".checkpoints")), Dir: func(int64) string { return ws },
		Ensure: func(int64) error { ensured++; return os.MkdirAll(ws, 0o700) }}
	first, err := s.Snapshot(ctx, 10, "会话 1 第 1 轮开始")
	if err != nil {
		t.Fatalf("目录不存在时应先建目录再打快照: %v", err)
	}
	if ensured != 1 {
		t.Fatalf("Ensure 应调用一次, 得到 %d", ensured)
	}
	write(t, ws, "made.txt", "by the round")
	if _, err := s.Restore(ctx, 10, first); err != nil {
		t.Fatal(err)
	}
	if got := read(ws, "made.txt"); got != "<missing>" {
		t.Fatalf("恢复到第一轮之前, 这一轮写的文件应删掉, 得到 %q", got)
	}
	if _, err := s.Snapshot(ctx, 10, "again"); err != nil || ensured != 1 {
		t.Fatalf("目录已在时不调 Ensure: %v, %d 次", err, ensured)
	}
}

// 等工作空间的锁也看期限: 别的操作占着锁时, 期限到了就返回 ctx 的错误, 不一直等.
func TestWaitingForTheWorkspaceLockHonoursTheDeadline(t *testing.T) {
	if !Available() {
		t.Skip("没有 git")
	}
	dir := t.TempDir()
	s := &Store{GitDir: gitDirs(t.TempDir()), Dir: func(int64) string { return dir }}
	unlock, err := s.lock(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if _, err := s.Snapshot(ctx, 1, "x"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("锁被占着时期限到了应返回 ctx 的错误: %v", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("应在期限前后返回, 用了 %s", d)
	}
}

// git 被期限杀掉之后, 它派生的子进程还拿着输出管道时, 至多再等 waitDelay 就返回.
func TestAGitThatLeavesAChildHoldingItsOutputStillReturns(t *testing.T) {
	bin := t.TempDir()
	fake := "#!/bin/sh\nsleep 5 &\nsleep 5\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	old := waitDelay
	waitDelay = 200 * time.Millisecond
	defer func() { waitDelay = old }()
	dir := t.TempDir()
	s := &Store{GitDir: gitDirs(t.TempDir()), Dir: func(int64) string { return dir }}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if _, err := s.Snapshot(ctx, 1, "x"); err == nil {
		t.Fatal("git 被杀掉应报错")
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("应在期限加 waitDelay 前后返回, 用了 %s", d)
	}
}

// 回收: 库里引用着的快照与最近的快照 (HEAD) 留着, 别的过了保留期就删掉, 留着的照样能恢复; 引用撤掉之后它也被回收.
// 保留期内的快照不论引不引用都留着. 仓库还没建出来时什么也不做.
func TestPruneKeepsReferencedSnapshotsOnly(t *testing.T) {
	if !Available() {
		t.Skip("没有 git")
	}
	root := t.TempDir()
	ws := filepath.Join(root, "1")
	s := &Store{GitDir: gitDirs(filepath.Join(root, ".checkpoints")), Dir: func(int64) string { return ws }}
	ctx := context.Background()
	if err := s.Prune(ctx, 1, nil); err != nil {
		t.Fatalf("仓库还没建出来: %v", err)
	}
	var snaps []string
	for _, v := range []string{"v1", "v2", "v3"} {
		write(t, ws, "a.txt", v)
		c, err := s.Snapshot(ctx, 1, v)
		if err != nil {
			t.Fatal(err)
		}
		snaps = append(snaps, c)
	}
	exists := func(c string) bool {
		_, err := s.git(ctx, 1, "cat-file", "-e", c+"^{commit}")
		return err == nil
	}
	if err := s.Prune(ctx, 1, nil); err != nil || !exists(snaps[0]) || !exists(snaps[1]) {
		t.Fatalf("保留期内的都留着: %v", err)
	}
	defer func(d time.Duration) { retain = d }(retain)
	retain = 0
	if err := s.Prune(ctx, 1, []string{snaps[0], strings.Repeat("0", 40), "bogus"}); err != nil {
		t.Fatal(err)
	}
	if !exists(snaps[0]) || exists(snaps[1]) || !exists(snaps[2]) {
		t.Fatalf("留引用着的与 HEAD, 删别的: %v %v %v", exists(snaps[0]), exists(snaps[1]), exists(snaps[2]))
	}
	if _, err := s.Restore(ctx, 1, snaps[0]); err != nil || read(ws, "a.txt") != "v1" {
		t.Fatalf("留着的照样能恢复: %v %q", err, read(ws, "a.txt"))
	}
	write(t, ws, "a.txt", "v4")
	if _, err := s.Snapshot(ctx, 1, "v4"); err != nil {
		t.Fatal(err)
	}
	if err := s.Prune(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	if exists(snaps[0]) || exists(snaps[2]) {
		t.Fatal("引用撤掉之后回收")
	}
}
