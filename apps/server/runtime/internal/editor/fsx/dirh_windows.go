//go:build windows

package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Windows 缺乏 openat/O_NOFOLLOW, 遍历与写入统一经 os.Root 并在逐段 Lstat 时拒绝符号链接与目录联接; 无法获取硬链接数 (linkCount 恒为 0).

const (
	oNonblock  = 0
	oDirectory = 0
)

func linkCount(fs.FileInfo) uint64 { return 0 }

type dirHandle struct {
	rt   *os.Root
	rel  string
	f    *os.File
	name string
}

// checkName 约束 name 为单个路径分量, 禁止路径分隔符, ".." 与 ":" (盘符及 NTFS 数据流).
func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, `/\:`) {
		return invalidf("not a single path component: %q", name)
	}
	return nil
}

func linked(st fs.FileInfo) bool { return st.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 }

func openTopDir(rt *os.Root, p string) (*dirHandle, error) {
	f, err := openDir(rt, p)
	if err != nil {
		return nil, err
	}
	return &dirHandle{rt: rt, rel: path.Clean(p), f: f, name: f.Name()}, nil
}

func (d *dirHandle) openChild(name string) (*dirHandle, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	rel := path.Join(d.rel, name)
	st, err := d.rt.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if linked(st) || !st.IsDir() {
		return nil, invalidf("not a directory: %s", name)
	}
	f, err := openDir(d.rt, rel)
	if err != nil {
		return nil, err
	}
	return &dirHandle{rt: d.rt, rel: rel, f: f, name: f.Name()}, nil
}

func (d *dirHandle) lstatRegular(name string) (int64, bool, error) {
	if err := checkName(name); err != nil {
		return 0, false, err
	}
	st, err := d.rt.Lstat(path.Join(d.rel, name))
	if err != nil {
		return 0, false, err
	}
	return st.Size(), st.Mode().IsRegular(), nil
}

func (d *dirHandle) openRegular(name string) (*os.File, fs.FileInfo, error) {
	_, regular, err := d.lstatRegular(name)
	if err != nil {
		return nil, nil, err
	}
	if !regular {
		return nil, nil, invalidf("not a regular file: %s", name)
	}
	f, err := d.rt.Open(path.Join(d.rel, name))
	if err != nil {
		return nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, invalidf("not a regular file: %s", name)
	}
	return f, st, nil
}

// checkParents 逐段 Lstat 校验父目录 (拒绝符号链接与目录联接), create 为真时补建缺失目录.
func checkParents(rt *os.Root, p string, create bool) error {
	parts := strings.Split(p, "/")
	cur := "."
	for _, name := range parts[:len(parts)-1] {
		if err := checkName(name); err != nil {
			return err
		}
		cur = path.Join(cur, name)
		st, err := rt.Lstat(cur)
		if create && errors.Is(err, fs.ErrNotExist) {
			if merr := rt.Mkdir(cur, 0o755); merr != nil && !errors.Is(merr, fs.ErrExist) {
				return merr
			}
			st, err = rt.Lstat(cur)
		}
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("%w: %s", ErrNotExist, p)
			}
			return err
		}
		if linked(st) || !st.IsDir() {
			return invalidf("cannot operate on %s: %s on the path is not a directory, or is a symbolic link", p, name)
		}
	}
	return checkName(parts[len(parts)-1])
}

func openWritable(rt *os.Root, p string, create bool) (*os.File, error) {
	if err := checkParents(rt, p, create); err != nil {
		return nil, err
	}
	flags := os.O_RDWR
	switch st, err := rt.Lstat(p); {
	case err == nil:
		if linked(st) {
			return nil, invalidf("cannot write through a symbolic link on the path: %s", p)
		}
		if !st.Mode().IsRegular() {
			return nil, invalidf("cannot write to something that is not a regular file: %s", p)
		}
	case errors.Is(err, fs.ErrNotExist):
		if !create {
			return nil, fmt.Errorf("%w: %s", ErrNotExist, p)
		}
		flags |= os.O_CREATE
	default:
		return nil, err
	}
	f, err := rt.OpenFile(p, flags, 0o644)
	if err != nil {
		return nil, mapErr(err)
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !st.Mode().IsRegular() {
		f.Close()
		return nil, invalidf("cannot write to something that is not a regular file: %s", p)
	}
	return f, nil
}

func openTarget(rt *os.Root, p string, create bool) (*dirHandle, string, *os.File, error) {
	if err := checkParents(rt, p, create); err != nil {
		return nil, "", nil, err
	}
	f, err := openWritable(rt, p, false)
	if err != nil && !(create && IsNotExist(err)) {
		return nil, "", nil, err
	}
	dir, err := openTopDir(rt, path.Dir(p))
	if err != nil {
		if f != nil {
			f.Close()
		}
		return nil, "", nil, err
	}
	return dir, path.Base(p), f, nil
}

func (d *dirHandle) createTemp(name string, perm fs.FileMode) (*os.File, string, error) {
	for range 100 {
		tmp := tempName(name)
		f, err := d.rt.OpenFile(path.Join(d.rel, tmp), os.O_RDWR|os.O_CREATE|os.O_EXCL, perm)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		return f, tmp, nil
	}
	return nil, "", fmt.Errorf("cannot create a temporary file next to %s", name)
}

func (d *dirHandle) same(name string, st fs.FileInfo) bool {
	cur, err := d.rt.Lstat(path.Join(d.rel, name))
	if st == nil {
		return errors.Is(err, fs.ErrNotExist)
	}
	return err == nil && os.SameFile(cur, st)
}

func (d *dirHandle) rename(from, to string) error {
	return d.rt.Rename(path.Join(d.rel, from), path.Join(d.rel, to))
}

func (d *dirHandle) remove(name string) error { return d.rt.Remove(path.Join(d.rel, name)) }

func mkdirNoFollow(rt *os.Root, p string) error {
	if err := checkParents(rt, p, true); err != nil {
		return err
	}
	if err := rt.Mkdir(p, 0o755); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", ErrExist, p)
		}
		return err
	}
	return nil
}

func createNoFollow(rt *os.Root, p string) error {
	if err := checkParents(rt, p, true); err != nil {
		return err
	}
	f, err := rt.OpenFile(p, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s", ErrExist, p)
		}
		return err
	}
	return f.Close()
}

func moveNoFollow(rt *os.Root, src, dst string) error {
	if err := checkParents(rt, src, false); err != nil {
		return err
	}
	if _, err := rt.Lstat(src); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%w: %s", ErrNotExist, src)
		}
		return err
	}
	if err := checkParents(rt, dst, true); err != nil {
		return err
	}
	switch _, err := rt.Lstat(dst); {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrExist, dst)
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	return rt.Rename(src, dst)
}

func removeNoFollow(rt *os.Root, p string) error {
	if err := checkParents(rt, p, false); err != nil {
		if errors.Is(err, ErrNotExist) {
			return nil
		}
		return err
	}
	return rt.RemoveAll(p)
}
