package fsx

import (
	"io/fs"
	"os"
	"path/filepath"
)

// DirFS 返回基于 os.Root 的只读 fs.FS, 限制符号链接逃逸且仅打开普通文件与目录; 每次 Open 独立打开根目录.
func DirFS(dir string) fs.FS { return dirFS(dir) }

type dirFS string

func (d dirFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	rt, err := os.OpenRoot(string(d))
	if err != nil {
		return nil, err
	}
	defer rt.Close() // 已打开的文件持独立句柄, 关闭根不影响后续读取
	p := filepath.FromSlash(name)
	st, err := rt.Stat(p)
	if err != nil {
		return nil, mapErr(err)
	}
	if st.IsDir() {
		return openDir(rt, p)
	}
	f, _, err := openRegular(rt, p)
	return f, err
}
