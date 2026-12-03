package fsx

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// FS 统一宿主机 (*Root) 与沙箱容器 (remote.Root) 的文件系统操作接口.
type FS interface {
	Reach(in string) (Spot, error)
	ReachLink(in string) (Spot, error)
	List(rel string) ([]Entry, error)
	Read(rel string, offset, limit, budget int) (string, Sum, error)
	ReadAll(rel string) (string, int64, error)
	File(rel string) (string, int64, error)
	ReadBytes(rel string, limit int64) ([]byte, error)
	Write(rel, content string) error
	WriteFile(rel string, data []byte) error
	Mkdir(rel string) error
	Create(rel string) error
	Move(from, to string) error
	Delete(rel string) error
	Rewrite(rel string, create bool, fn func(old []byte, existed bool) ([]byte, error)) error
	Glob(ctx context.Context, pattern, rel string, gitignore bool) ([]Entry, string, error)
	Grep(ctx context.Context, o GrepOptions) ([]GrepFile, string, error)
	Find(ctx context.Context, query string, limit int, gitignore bool) ([]Entry, error)
}

// Spot 表示路径解析落点: Root 为所属根 (远程返回时为 nil), Dir 为解引用后的根路径, Label 为展示路径.
type Spot struct {
	Root   FS     `json:"-"`
	Dir    string `json:"dir"`
	Rel    string `json:"rel"`
	Label  string `json:"label"`
	Prefix string `json:"prefix,omitempty"`
}

func (s Spot) Show(rel string) string { return s.Prefix + rel }

// Path 返回解引用后的斜杠绝对路径.
func (s Spot) Path() string { return path.Join(filepath.ToSlash(s.Dir), s.Rel) }

// Reach 先解引用符号链接再定位所属根: 落入默认工作目录的返回根相对路径, 其余按系统根返回绝对路径 (~ 展开为主目录).
func (r *Root) Reach(in string) (Spot, error) {
	abs, err := r.locate(in)
	if err != nil {
		return Spot{}, err
	}
	if at, ok := r.own(abs); ok {
		return at, nil
	}
	top := filepath.ToSlash(filepath.VolumeName(filepath.FromSlash(abs))) + "/"
	fs, err := New(filepath.FromSlash(top))
	if err != nil {
		return Spot{}, err
	}
	rel := strings.TrimPrefix(abs, top)
	label := top + rel
	if rel == "" {
		rel, label = ".", top
	}
	return Spot{Root: fs, Dir: fs.Dir, Rel: rel, Label: label, Prefix: top}, nil
}

func (r *Root) locate(in string) (string, error) {
	rel, err := r.Resolve(in)
	switch {
	case err == nil:
		return realPath(path.Join(filepath.ToSlash(r.Dir), rel)), nil
	case !errors.Is(err, ErrOutside):
		return "", err
	}
	abs := r.clean(in)
	if abs == "~" || strings.HasPrefix(abs, "~/") {
		if home, herr := os.UserHomeDir(); herr == nil {
			abs = path.Join(filepath.ToSlash(home), abs[1:])
		}
	}
	if !strings.HasPrefix(abs, "/") && !filepath.IsAbs(filepath.FromSlash(abs)) {
		abs = path.Join(filepath.ToSlash(r.Dir), abs)
	}
	return realPath(path.Clean(abs)), nil
}

func (r *Root) own(abs string) (Spot, bool) {
	rel, ok := relIn(realPath(filepath.ToSlash(r.Dir)), abs)
	if !ok {
		return Spot{}, false
	}
	return Spot{Root: r, Dir: r.Dir, Rel: rel, Label: rel}, true
}

func relIn(dir, abs string) (string, bool) {
	if abs == dir {
		return ".", true
	}
	prefix := strings.TrimSuffix(dir, "/") + "/"
	if strings.HasPrefix(abs, prefix) {
		return abs[len(prefix):], true
	}
	return "", false
}

// ReachLink 同 Reach 但保留末段符号链接本身, 供删除与移动使用.
func (r *Root) ReachLink(in string) (Spot, error) {
	dir, base := path.Split(filepath.ToSlash(strings.TrimSpace(in)))
	if base == "" || base == "." || base == ".." {
		return r.Reach(in)
	}
	if dir == "" {
		dir = "."
	}
	at, err := r.Reach(dir)
	if err != nil {
		return Spot{}, err
	}
	rel := path.Join(at.Rel, base)
	return Spot{Root: at.Root, Dir: at.Dir, Rel: rel, Label: at.Show(rel), Prefix: at.Prefix}, nil
}

// realPath 解引用路径中已存在的最长前缀并拼接剩余尾段 (兼容待创建路径).
func realPath(p string) string {
	native := filepath.FromSlash(p)
	tail := ""
	for cur := native; ; {
		if real, err := filepath.EvalSymlinks(cur); err == nil {
			return filepath.ToSlash(filepath.Join(real, tail))
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return filepath.ToSlash(native)
		}
		tail = filepath.Join(filepath.Base(cur), tail)
		cur = parent
	}
}
