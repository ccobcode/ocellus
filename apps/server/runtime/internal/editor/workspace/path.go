package workspace

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ExpandHome 展开路径开头的 ~ 为当前用户主目录 (兼容 ~/ 与 ~\), 保留尾部分隔符.
func ExpandHome(path string) string {
	if path != "~" && !strings.HasPrefix(path, "~/") && !strings.HasPrefix(path, `~\`) {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	out := filepath.Join(home, path[1:])
	if last := path[len(path)-1]; (last == '/' || last == '\\') && !strings.HasSuffix(out, string(filepath.Separator)) {
		out += string(filepath.Separator)
	}
	return out
}

// DirectoryError 封装工作空间目录校验失败原因, Key/Args 对应控制台词表 errors.<Key>.
type DirectoryError struct {
	Key  string
	Args map[string]any
	Msg  string
}

func (e *DirectoryError) Error() string                      { return ErrInvalidDirectory.Error() + ": " + e.Msg }
func (e *DirectoryError) Unwrap() error                      { return ErrInvalidDirectory }
func (e *DirectoryError) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

func ErrDirEmpty() error { return &DirectoryError{Key: "directory.empty", Msg: "no path given"} }
func ErrDirRelative(path string) error {
	return &DirectoryError{Key: "directory.relative", Args: map[string]any{"path": path}, Msg: "write an absolute path: " + path}
}
func ErrDirMissing(path string) error {
	return &DirectoryError{Key: "directory.missing", Args: map[string]any{"path": path}, Msg: "does not exist: " + path}
}
func ErrDirNotDir(path string) error {
	return &DirectoryError{Key: "directory.notDir", Args: map[string]any{"path": path}, Msg: "not a directory: " + path}
}
func ErrDirUnreadable(path string, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err // 仅保留底层系统错误原因, 路径由 path 参数提供
	}
	return &DirectoryError{Key: "directory.unreadable", Args: map[string]any{"path": path, "error": err.Error()}, Msg: "cannot open " + path + ": " + err.Error()}
}
func ErrDirNoAccess(path string) error {
	return &DirectoryError{Key: "directory.noAccess", Args: map[string]any{"path": path}, Msg: "Ocellus cannot read and write " + path}
}
func ErrDirRuntime(path, runtime string) error {
	return &DirectoryError{Key: "directory.runtime", Args: map[string]any{"path": path, "runtime": runtime},
		Msg: path + " overlaps the runtime directory " + runtime}
}

// ErrInvalidDirectory 表示候选工作空间目录不合规 (空路径, 相对路径, 不存在, 无权限或与运行时目录重叠).
var ErrInvalidDirectory = errors.New("the directory cannot be used")

var ErrWorkspaceBusy = errors.New("a session or a background shell is running in the workspace; change the directory after they stop")

var ErrInvalidEnvironment = errors.New("invalid execution environment settings")
