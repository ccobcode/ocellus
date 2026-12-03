// Package gitx 在工作空间执行环境中运行 git 并解析状态, 分支与差异.
// 命令以 git -C <repo> 执行, 禁用凭据提示与外部 diff, 使用 LC_ALL=C 与 GIT_LITERAL_PATHSPECS=1.
package gitx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// Exec 在工作空间执行环境中运行命令 (沙箱模式为 Box.Exec, 无沙箱时为 sandbox.Host).
type Exec func(ctx context.Context, c sandbox.Cmd) (sandbox.Output, error)

var ErrUnavailable = errors.New("git is not installed")

const (
	LocalTimeout   = 30 * time.Second
	NetworkTimeout = 2 * time.Minute
)

const MaxDiff = 512 << 10

var ErrGit = errors.New("git failed")

type Error struct {
	Args    []string
	Message string
}

func (e *Error) Is(target error) bool { return target == ErrGit }

func (e *Error) ErrorKey() (string, map[string]any) {
	return "git.failed", map[string]any{"error": e.Error()}
}

func (e *Error) Error() string {
	if e.Message == "" {
		return "git " + strings.Join(e.Args, " ") + " failed"
	}
	return e.Message
}

func Run(ctx context.Context, x Exec, dir string, timeout time.Duration, args ...string) ([]byte, error) {
	return run(ctx, x, dir, timeout, false, nil, args...)
}

// run 执行 git 命令; exit1 为真时将退出码 1 视为成功 (供 git diff --no-index 使用).
func run(ctx context.Context, x Exec, dir string, timeout time.Duration, exit1 bool, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := x(ctx, sandbox.Cmd{
		Args: append([]string{"git", "-C", dir}, args...), Dir: dir, Stdin: stdin,
		Env: []string{"GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C", "GIT_PAGER=cat", "GIT_LITERAL_PATHSPECS=1"},
	})
	switch {
	case errors.Is(err, sandbox.ErrNoProgram):
		return nil, ErrUnavailable
	case ctx.Err() == context.DeadlineExceeded:
		return nil, &Error{Args: args, Message: fmt.Sprintf("git %s timed out after %s", args[0], timeout)}
	case err != nil:
		return nil, err
	case out.ExitCode == 0 || (exit1 && out.ExitCode == 1):
		return out.Stdout, nil
	}
	msg := strings.TrimSpace(string(out.Stderr))
	if msg == "" {
		msg = strings.TrimSpace(string(out.Stdout))
	}
	return nil, &Error{Args: args, Message: msg}
}

// Toplevel 返回 dir 所在仓库根, 优先保留 dir 自身路径拼写 (经 --show-cdup 推导并用 os.SameFile 校验) 以兼容大小写不敏感路径与符号链接.
func Toplevel(ctx context.Context, x Exec, dir string) (string, error) {
	out, err := Run(ctx, x, dir, LocalTimeout, "rev-parse", "--show-toplevel", "--show-cdup")
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	top := filepath.Clean(lines[0])
	cdup := ""
	if len(lines) > 1 {
		cdup = lines[1]
	}
	root := filepath.Clean(filepath.Join(dir, filepath.FromSlash(cdup)))
	a, errA := os.Stat(root)
	b, errB := os.Stat(top)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		return top, nil
	}
	return root, nil
}

// Change 表示单个变更文件: Path 为相对仓库根的斜杠路径, Status 为单字母状态码, Orig 为重命名或复制源路径.
type Change struct {
	Path   string `json:"path"`
	Status string `json:"status"`
	Orig   string `json:"orig,omitempty"`
}

// Status 为仓库状态快照; Ignored 中的被忽略目录以 "/" 结尾且不展开.
type Status struct {
	Branch    string   `json:"branch"`
	Detached  bool     `json:"detached"`
	Upstream  string   `json:"upstream,omitempty"`
	Ahead     int      `json:"ahead"`
	Behind    int      `json:"behind"`
	Staged    []Change `json:"staged"`
	Changes   []Change `json:"changes"`
	Untracked []Change `json:"untracked"`
	Conflicts []Change `json:"conflicts"`
	Ignored   []string `json:"ignored"`
}

// ReadStatus 经 --porcelain=v2 -z --ignored=matching 读取仓库状态 (被忽略目录仅报目录自身).
func ReadStatus(ctx context.Context, x Exec, root string) (*Status, error) {
	out, err := Run(ctx, x, root, LocalTimeout, "status", "--porcelain=v2", "--branch", "-z", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return nil, err
	}
	return ParseStatus(out), nil
}

func ParseStatus(out []byte) *Status {
	s := &Status{Staged: []Change{}, Changes: []Change{}, Untracked: []Change{}, Conflicts: []Change{}, Ignored: []string{}}
	var oid string
	entries := strings.Split(string(out), "\x00")
	for i := 0; i < len(entries); i++ {
		e := entries[i]
		switch {
		case strings.HasPrefix(e, "# branch.oid "):
			oid = strings.TrimPrefix(e, "# branch.oid ")
		case strings.HasPrefix(e, "# branch.head "):
			s.Branch = strings.TrimPrefix(e, "# branch.head ")
		case strings.HasPrefix(e, "# branch.upstream "):
			s.Upstream = strings.TrimPrefix(e, "# branch.upstream ")
		case strings.HasPrefix(e, "# branch.ab "):
			for _, f := range strings.Fields(strings.TrimPrefix(e, "# branch.ab ")) {
				n, _ := strconv.Atoi(f[1:])
				if f[0] == '+' {
					s.Ahead = n
				} else {
					s.Behind = n
				}
			}
		case strings.HasPrefix(e, "1 "), strings.HasPrefix(e, "2 "):
			// 1 XY sub mH mI mW hH hI path; 2 XY sub mH mI mW hH hI Xscore path, 下项为源路径
			fields := strings.SplitN(e, " ", map[byte]int{'1': 9, '2': 10}[e[0]])
			if len(fields) < 9 {
				continue
			}
			xy, path, orig := fields[1], fields[len(fields)-1], ""
			if e[0] == '2' && i+1 < len(entries) {
				i++
				orig = entries[i]
			}
			if xy[0] != '.' {
				s.Staged = append(s.Staged, Change{Path: path, Status: string(xy[0]), Orig: orig})
			}
			if xy[1] != '.' {
				s.Changes = append(s.Changes, Change{Path: path, Status: string(xy[1])})
			}
		case strings.HasPrefix(e, "u "):
			// u XY sub m1 m2 m3 mW h1 h2 h3 path
			if fields := strings.SplitN(e, " ", 11); len(fields) == 11 {
				s.Conflicts = append(s.Conflicts, Change{Path: fields[10], Status: "U"})
			}
		case strings.HasPrefix(e, "? "):
			s.Untracked = append(s.Untracked, Change{Path: strings.TrimPrefix(e, "? "), Status: "?"})
		case strings.HasPrefix(e, "! "):
			s.Ignored = append(s.Ignored, strings.TrimPrefix(e, "! "))
		}
	}
	if s.Branch == "(detached)" {
		s.Detached = true
		s.Branch = oid
		if len(oid) > 7 {
			s.Branch = oid[:7]
		}
	}
	return s
}

// Diff 返回文件统一差异 (禁用外部 diff 程序以保证格式稳定), 超过 MaxDiff 时截断并设 truncated=true.
func Diff(ctx context.Context, x Exec, root, path string, staged, untracked bool) (diff string, truncated bool, err error) {
	var out []byte
	switch {
	case untracked:
		out, err = run(ctx, x, root, LocalTimeout, true, nil, "diff", "--no-color", "--no-ext-diff", "--no-index", "--", "/dev/null", path)
	case staged:
		out, err = Run(ctx, x, root, LocalTimeout, "diff", "--no-color", "--no-ext-diff", "--cached", "--", path)
	default:
		out, err = Run(ctx, x, root, LocalTimeout, "diff", "--no-color", "--no-ext-diff", "--", path)
	}
	if err != nil {
		return "", false, err
	}
	if len(out) > MaxDiff {
		return string(out[:MaxDiff]), true, nil
	}
	return string(out), false, nil
}

// Branches 返回本地分支列表, 当前分支排首位.
func Branches(ctx context.Context, x Exec, root string) ([]string, error) {
	out, err := Run(ctx, x, root, LocalTimeout, "for-each-ref", "--format=%(HEAD)%(refname:short)", "--sort=-committerdate", "refs/heads")
	if err != nil {
		return nil, err
	}
	var current string
	branches := []string{}
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		name := line[1:]
		if line[0] == '*' {
			current = name
			continue
		}
		branches = append(branches, name)
	}
	if current != "" {
		branches = append([]string{current}, branches...)
	}
	return branches, nil
}
