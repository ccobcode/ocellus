//go:build unix

package fsx

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

// dirHandle 持有单层目录 fd, 子项经 openat(..., O_NOFOLLOW) 逐段打开以消除路径替换窗口并防止 FIFO 阻塞.
type dirHandle struct {
	f    *os.File
	fd   int
	name string // 供 ReadDir 在未知 d_type 文件系统上回退 lstat
}

func openTopDir(rt *os.Root, p string) (*dirHandle, error) {
	f, err := openDir(rt, p)
	if err != nil {
		return nil, err
	}
	return &dirHandle{f: f, fd: int(f.Fd()), name: f.Name()}, nil
}

// checkName 约束 name 为单个路径分量, 禁止含 "/" 或 "..".
func checkName(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return invalidf("not a single path component: %q", name)
	}
	return nil
}

func openat(dirfd int, name string, flags int, perm uint32) (int, error) {
	for {
		fd, err := unix.Openat(dirfd, name, flags|unix.O_CLOEXEC, perm)
		if err != unix.EINTR {
			return fd, err
		}
	}
}

func fstatat(dirfd int, name string, st *unix.Stat_t) error {
	for {
		err := unix.Fstatat(dirfd, name, st, unix.AT_SYMLINK_NOFOLLOW)
		if err != unix.EINTR {
			return err
		}
	}
}

// openChild 以 O_DIRECTORY|O_NONBLOCK|O_NOFOLLOW 打开子目录, 拒绝符号链接与命名管道.
func (d *dirHandle) openChild(name string) (*dirHandle, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	fd, err := openat(d.fd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, &fs.PathError{Op: "openat", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), path.Join(d.name, name))
	if st, err := f.Stat(); err != nil || !st.IsDir() {
		f.Close()
		return nil, invalidf("not a directory: %s", name)
	}
	return &dirHandle{f: f, fd: fd, name: f.Name()}, nil
}

func (d *dirHandle) lstatRegular(name string) (int64, bool, error) {
	if err := checkName(name); err != nil {
		return 0, false, err
	}
	var st unix.Stat_t
	if err := fstatat(d.fd, name, &st); err != nil {
		return 0, false, err
	}
	return int64(st.Size), uint32(st.Mode)&unix.S_IFMT == unix.S_IFREG, nil
}

// openRegular 先 fstatat 再以 O_NONBLOCK|O_NOFOLLOW 打开并用 fstat 复核, 避免打开设备文件引发副作用.
func (d *dirHandle) openRegular(name string) (*os.File, fs.FileInfo, error) {
	_, regular, err := d.lstatRegular(name)
	if err != nil {
		return nil, nil, err
	}
	if !regular {
		return nil, nil, invalidf("not a regular file: %s", name)
	}
	fd, err := openat(d.fd, name, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, &fs.PathError{Op: "openat", Path: name, Err: err}
	}
	f := os.NewFile(uintptr(fd), path.Join(d.name, name))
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

func (d *dirHandle) mkdir(name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	for {
		err := unix.Mkdirat(d.fd, name, 0o755)
		if err != unix.EINTR {
			return err
		}
	}
}

// mkdirNoFollow 逐级 O_NOFOLLOW 创建目录及缺失父目录, 目标已存在返回 ErrExist.
func mkdirNoFollow(rt *os.Root, p string) error {
	dir, name, err := openParent(rt, p, true)
	if err != nil {
		return err
	}
	defer dir.close()
	if err := dir.mkdir(name); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return fmt.Errorf("%w: %s", ErrExist, p)
		}
		return &fs.PathError{Op: "mkdirat", Path: p, Err: err}
	}
	return nil
}

// createNoFollow 逐级 O_NOFOLLOW 创建空文件及缺失父目录, 目标已存在返回 ErrExist 且不截断既有文件.
func createNoFollow(rt *os.Root, p string) error {
	dir, name, err := openParent(rt, p, true)
	if err != nil {
		return err
	}
	defer dir.close()
	var st unix.Stat_t
	switch err := fstatat(dir.fd, name, &st); {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrExist, p)
	case !errors.Is(err, unix.ENOENT):
		return err
	}
	f, err := dir.openWritableFile(name, p, true)
	if err != nil {
		return err
	}
	return f.Close()
}

// openWritable 逐级 O_NOFOLLOW 打开普通文件读写 (不带 O_TRUNC 避免误截断), 经 fstat 复核类型.
func openWritable(rt *os.Root, p string, create bool) (*os.File, error) {
	dir, name, err := openParent(rt, p, create)
	if err != nil {
		return nil, err
	}
	defer dir.close()
	return dir.openWritableFile(name, p, create)
}

// openTarget 逐级 O_NOFOLLOW 打开父目录与原文件句柄供原子替换; create 为真且目标缺失时原文件返回 nil.
func openTarget(rt *os.Root, p string, create bool) (*dirHandle, string, *os.File, error) {
	dir, name, err := openParent(rt, p, create)
	if err != nil {
		return nil, "", nil, err
	}
	f, err := dir.openWritableFile(name, p, false)
	if err != nil && !(create && IsNotExist(err)) {
		dir.close()
		return nil, "", nil, err
	}
	return dir, name, f, nil
}

// createTemp 在目录内以 O_EXCL|O_NOFOLLOW 创建独占临时文件.
func (d *dirHandle) createTemp(name string, perm fs.FileMode) (*os.File, string, error) {
	for range 100 {
		tmp := tempName(name)
		fd, err := openat(d.fd, tmp, unix.O_RDWR|unix.O_CREAT|unix.O_EXCL|unix.O_NOFOLLOW, uint32(perm))
		if errors.Is(err, unix.EEXIST) {
			continue
		}
		if err != nil {
			return nil, "", &fs.PathError{Op: "openat", Path: tmp, Err: err}
		}
		return os.NewFile(uintptr(fd), path.Join(d.name, tmp)), tmp, nil
	}
	return nil, "", fmt.Errorf("cannot create a temporary file next to %s", name)
}

// same 以 fstatat 比对设备号与 inode 确认目标未被并发替换; st 为 nil 时确认目标仍不存在.
func (d *dirHandle) same(name string, st fs.FileInfo) bool {
	var cur unix.Stat_t
	err := fstatat(d.fd, name, &cur)
	if st == nil {
		return errors.Is(err, unix.ENOENT)
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	return err == nil && ok && uint64(cur.Dev) == uint64(sys.Dev) && uint64(cur.Ino) == uint64(sys.Ino)
}

// rename 原子覆盖目录项本身 (目标为符号链接时不跟随).
func (d *dirHandle) rename(from, to string) error { return renameat(d.fd, from, d.fd, to) }

func (d *dirHandle) remove(name string) error { return unlinkat(d.fd, name, 0) }

func renameat(oldfd int, oldname string, newfd int, newname string) error {
	for {
		err := unix.Renameat(oldfd, oldname, newfd, newname)
		if err != unix.EINTR {
			return err
		}
	}
}

// openParent 自根目录逐段 O_NOFOLLOW 打开父目录, 路径分量被替换为符号链接时立即失败.
func openParent(rt *os.Root, p string, create bool) (*dirHandle, string, error) {
	parts := strings.Split(p, "/")
	dir, err := openTopDir(rt, ".")
	if err != nil {
		return nil, "", mapErr(err)
	}
	for _, name := range parts[:len(parts)-1] {
		next, err := dir.openChild(name)
		if create && errors.Is(err, unix.ENOENT) {
			if merr := dir.mkdir(name); merr != nil && !errors.Is(merr, unix.EEXIST) {
				dir.close()
				return nil, "", merr
			}
			next, err = dir.openChild(name)
		}
		if err != nil {
			dir.close()
			if errors.Is(err, unix.ENOENT) {
				return nil, "", fmt.Errorf("%w: %s", ErrNotExist, p)
			}
			return nil, "", invalidf("cannot operate on %s: %s on the path is not a directory, or is a symbolic link", p, name)
		}
		dir.close()
		dir = next
	}
	return dir, parts[len(parts)-1], nil
}

// moveNoFollow 逐级 O_NOFOLLOW 校验源与目标父目录后 renameat (源为符号链接时移动链接本身), 目标已存在返回 ErrExist.
func moveNoFollow(rt *os.Root, src, dst string) error {
	sdir, sname, err := openParent(rt, src, false)
	if err != nil {
		return err
	}
	defer sdir.close()
	var st unix.Stat_t
	if err := fstatat(sdir.fd, sname, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return fmt.Errorf("%w: %s", ErrNotExist, src)
		}
		return err
	}
	ddir, dname, err := openParent(rt, dst, true)
	if err != nil {
		return err
	}
	defer ddir.close()
	switch err := fstatat(ddir.fd, dname, &st); {
	case err == nil:
		return fmt.Errorf("%w: %s", ErrExist, dst)
	case !errors.Is(err, unix.ENOENT):
		return err
	}
	return renameat(sdir.fd, sname, ddir.fd, dname)
}

// removeNoFollow 逐级 O_NOFOLLOW 递归删除文件或目录 (符号链接按普通项删除), 缺失按成功处理.
func removeNoFollow(rt *os.Root, p string) error {
	dir, name, err := openParent(rt, p, false)
	if err != nil {
		if errors.Is(err, ErrNotExist) {
			return nil
		}
		return err
	}
	defer dir.close()
	return removeAllAt(dir, name)
}

func unlinkat(dirfd int, name string, flags int) error {
	for {
		err := unix.Unlinkat(dirfd, name, flags)
		if err != unix.EINTR {
			return err
		}
	}
}

func removeAllAt(d *dirHandle, name string) error {
	var st unix.Stat_t
	if err := fstatat(d.fd, name, &st); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return err
	}
	if uint32(st.Mode)&unix.S_IFMT != unix.S_IFDIR {
		if err := unlinkat(d.fd, name, 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
		return nil
	}
	for pass := 0; pass < 5; pass++ {
		child, err := d.openChild(name)
		if err != nil {
			return err
		}
		for {
			names, err := child.f.Readdirnames(256)
			for _, n := range names {
				if rerr := removeAllAt(child, n); rerr != nil {
					child.close()
					return rerr
				}
			}
			if err != nil || len(names) == 0 {
				break
			}
		}
		child.close()
		switch err := unlinkat(d.fd, name, unix.AT_REMOVEDIR); {
		case err == nil || errors.Is(err, unix.ENOENT):
			return nil
		case errors.Is(err, unix.ENOTEMPTY) || errors.Is(err, unix.EEXIST):
			continue // 并发写入导致目录非空, 重试清空
		default:
			return err
		}
	}
	return fmt.Errorf("the directory kept getting new entries and could not be removed: %s", name)
}

func (d *dirHandle) openWritableFile(name, p string, create bool) (*os.File, error) {
	flags := unix.O_RDWR | unix.O_NONBLOCK | unix.O_NOFOLLOW
	var lst unix.Stat_t
	switch err := fstatat(d.fd, name, &lst); {
	case err == nil:
		switch uint32(lst.Mode) & unix.S_IFMT {
		case unix.S_IFREG:
		case unix.S_IFLNK:
			return nil, invalidf("cannot write through a symbolic link on the path: %s", p)
		default:
			return nil, invalidf("cannot write to something that is not a regular file: %s", p)
		}
	case errors.Is(err, unix.ENOENT):
		if !create {
			return nil, fmt.Errorf("%w: %s", ErrNotExist, p)
		}
		flags |= unix.O_CREAT
	default:
		return nil, err
	}
	fd, err := openat(d.fd, name, flags, 0o644)
	if err != nil {
		if errors.Is(err, unix.ELOOP) {
			return nil, invalidf("cannot write through a symbolic link on the path: %s", p)
		}
		return nil, &fs.PathError{Op: "openat", Path: p, Err: err}
	}
	f := os.NewFile(uintptr(fd), path.Join(d.name, name))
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
