package fsx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	// MaxScanDirs 限制单次搜索进入的目录总数, 防止海量空目录拖慢遍历.
	MaxScanDirs = 20_000
	// MaxDepth 限制目录递归深度 (起点为第 0 层), 控制同时持有的目录 fd 数量.
	MaxDepth = 64
)

// 测试可覆写遍历上限
var scanDirsLimit, depthLimit = MaxScanDirs, MaxDepth

// excludedNames 为全局默认排除目录/文件名.
var excludedNames = map[string]bool{
	".git": true, ".svn": true, ".hg": true, "CVS": true, ".DS_Store": true, "Thumbs.db": true, "node_modules": true, "bower_components": true,
}

type scan struct {
	ctx     context.Context
	rt      *os.Root
	ignored map[string]bool
	dirs    int
	notes   []string
}

func newScan(ctx context.Context, rt *os.Root) *scan { return &scan{ctx: ctx, rt: rt} }

// ignore 加载 base 下的 git 忽略路径 (仅作用于子项, 显式指定排除目录作为起点时照常遍历).
func (s *scan) ignore(dir, base string, gitignore bool) {
	if !gitignore {
		return
	}
	s.ignored = map[string]bool{}
	for _, p := range gitIgnored(s.ctx, filepath.Join(dir, filepath.FromSlash(base))) {
		s.ignored[path.Join(base, p)] = true
	}
}

func (s *scan) excluded(p string, e fs.DirEntry) bool {
	return excludedNames[e.Name()] || s.ignored[p]
}

func (s *scan) note(format string, args ...any) {
	if msg := fmt.Sprintf(format, args...); !slices.Contains(s.notes, msg) {
		s.notes = append(s.notes, msg)
	}
}

func (s *scan) notice() string { return strings.Join(s.notes, "; ") }

type walkFn func(d *dirHandle, p string, e fs.DirEntry) error

// run 从 base 遍历普通文件 (上限 MaxScan, fn 返回 io.EOF 提前停止).
func (s *scan) run(base string, fn walkFn) error {
	top, err := openTopDir(s.rt, base)
	if err != nil {
		return nil
	}
	defer top.close()
	n := 0
	err = s.walk(top, base, 0, func(d *dirHandle, p string, e fs.DirEntry) error {
		if e.IsDir() {
			return nil
		}
		if n++; n > MaxScan {
			s.note("more than %d files to check; the rest were not checked", MaxScan)
			return io.EOF
		}
		return fn(d, p, e)
	})
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// walk 逐层持有 O_DIRECTORY|O_NONBLOCK 目录句柄 (O_NOFOLLOW) 手动遍历, 避免容器内将子目录切换为命名管道阻塞协程.
func (s *scan) walk(d *dirHandle, root string, depth int, fn walkFn) error {
	entries, truncated, err := d.readEntries(s.ctx, MaxScan)
	if err != nil {
		if s.ctx.Err() != nil {
			return s.ctx.Err()
		}
		return nil // 读不了的目录跳过
	}
	if truncated {
		s.note("directory %q has more than %d entries; only the first part was looked at", root, MaxScan)
	}
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, e := range entries {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		child := path.Join(root, e.Name())
		if s.excluded(child, e) {
			continue
		}
		if err := fn(d, child, e); err != nil {
			return err
		}
		if !e.IsDir() {
			continue
		}
		switch {
		case depth+1 > depthLimit:
			s.note("directories nest deeper than %d levels; deeper ones were not searched", depthLimit)
			continue
		case s.dirs >= scanDirsLimit:
			s.note("more than %d directories; the remaining ones were not searched", scanDirsLimit)
			continue
		}
		s.dirs++
		sub, err := d.openChild(e.Name())
		if err != nil {
			continue // 换成了符号链接 / 命名管道, 或读不了: 跳过
		}
		err = s.walk(sub, child, depth+1, fn)
		sub.close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *dirHandle) readEntries(ctx context.Context, max int) ([]fs.DirEntry, bool, error) {
	var out []fs.DirEntry
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		batch, err := d.f.ReadDir(512)
		out = append(out, batch...)
		if len(out) > max {
			return out[:max], true, nil
		}
		if errors.Is(err, io.EOF) {
			return out, false, nil
		}
		if err != nil {
			return nil, false, err
		}
	}
}

func (d *dirHandle) close() { d.f.Close() }

// statEntry 仅识别普通文件: 常规项经目录 fd 统计, 符号链接回退经 os.Root 解析目标以拦截越界.
func (s *scan) statEntry(d *dirHandle, p string, e fs.DirEntry) (int64, bool) {
	if e.Type()&fs.ModeSymlink != 0 {
		st, err := s.rt.Stat(p)
		if err != nil {
			return 0, false
		}
		return st.Size(), st.Mode().IsRegular()
	}
	size, ok, err := d.lstatRegular(e.Name())
	return size, ok && err == nil
}

func (s *scan) openEntry(d *dirHandle, p string, e fs.DirEntry) (*os.File, fs.FileInfo, error) {
	if e.Type()&fs.ModeSymlink != 0 {
		return openRegular(s.rt, p)
	}
	return d.openRegular(e.Name())
}
