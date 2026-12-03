package fsx

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 和文件工具有关的用例: 目录遍历的成本与上限, ctx, 改写已有文件不建文件, 写路径对中间符号链接的复核.

// edit 经 Rewrite 把文件里的 old 全部换成 new (不建文件), 返回替换的处数; 没有 old 时报错, 什么也不写.
func edit(root *Root, rel, old, new string) (int, error) {
	n := 0
	err := root.Rewrite(rel, false, func(data []byte, _ bool) ([]byte, error) {
		if n = strings.Count(string(data), old); n == 0 {
			return nil, errors.New("没有找到要替换的内容")
		}
		return []byte(strings.ReplaceAll(string(data), old, new)), nil
	})
	return n, err
}

// hit 是测试里看的一行命中.
type hit struct {
	Path string
	Line int
	Text string
}

// grepHits 收集命中行跑 Grep (glob 为空不限), 摊平成逐行的命中.
func grepHits(root *Root, ctx context.Context, pattern, rel, glob string, gitignore bool) ([]hit, string, error) {
	o := GrepOptions{Pattern: pattern, Path: rel, Lines: true, GitIgnore: gitignore}
	if glob != "" {
		o.Globs = []string{glob}
	}
	files, notice, err := root.Grep(ctx, o)
	var out []hit
	for _, f := range files {
		for _, l := range f.Lines {
			out = append(out, hit{f.Path, l.Line, l.Text})
		}
	}
	return out, notice, err
}

// mkDeep 在 dir 下建 levels 层嵌套目录, 最底下放一个 bottom.txt. 全程相对上一层的句柄, 不拼完整路径
// (macOS 的 PATH_MAX 只有 1024, 完整路径装不下这么深的目录).
func mkDeep(t *testing.T, dir string, levels int) {
	t.Helper()
	rt, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < levels; i++ {
		if err := rt.Mkdir("d", 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := rt.OpenRoot("d")
		if err != nil {
			t.Fatal(err)
		}
		rt.Close()
		rt = next
	}
	defer rt.Close()
	if err := rt.WriteFile("bottom.txt", []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// scanAll 跑一遍 Glob, Grep 与 Find 共用的遍历, 每个文件回调 fn, 返回遍历的错误.
func scanAll(t *testing.T, ctx context.Context, root *Root, fn func() error) error {
	t.Helper()
	rt, err := root.open()
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	return newScan(ctx, rt).run(".", func(*dirHandle, string, fs.DirEntry) error { return fn() })
}

// setLimits 临时改遍历的上限 (测试结束恢复).
func setLimits(t *testing.T, dirs, depth int) {
	t.Helper()
	d, p := scanDirsLimit, depthLimit
	scanDirsLimit, depthLimit = dirs, depth
	t.Cleanup(func() { scanDirsLimit, depthLimit = d, p })
}

// within 要求 fn 在 d 之内返回 (遍历慢得离谱时失败, 不是让测试挂到超时). d 是墙钟上限, 要防的是量级上的退化 (平方级: 2000 层要几分钟),
// 不是几毫秒的快慢 —— 机器有别的负载时偶发慢一点不该红. 超时之后先等 fn 的协程结束再判失败: 它还在遍历的话, 测试结束时 cleanup 还原的全局上限
// (setLimits) 会和它竞争 (race 下的 DATA RACE); 等也有个上限, 真卡死了不至于一直挂着.
func within(t *testing.T, d time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() { defer close(done); fn() }()
	select {
	case <-done:
	case <-time.After(d):
		select {
		case <-done:
		case <-time.After(2 * time.Minute):
		}
		t.Fatalf("%s 没有在 %v 内返回", what, d)
	}
}

// walkLimit 是遍历深目录的墙钟上限: 线性成本下 2000 层只要几十毫秒, 平方级退化要几分钟 —— 30 秒两头都稳.
const walkLimit = 30 * time.Second

// otherFile 在根里建 other/config: 符号链接被换进来时指向的别处.
func otherFile(t *testing.T, root *Root) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(root.Dir, "other"), 0o755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(root.Dir, "other", "config")
	if err := os.WriteFile(p, []byte("[core]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}
