// Package checkpoint 维护工作空间检查点影子 git 仓库 (checkpoints.git, 遵守工作目录 .gitignore 且不修改其 .git);
// 无引用快照由 Prune 回收, 宿主机缺少 git 时静默跳过.
package checkpoint

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

var ErrUnavailable = errors.New("checkpoints are not available")

var ErrNotFound = errors.New("no such checkpoint")

const timeout = time.Minute

const pruneTimeout = 15 * time.Minute

// retain 为快照最短保留期 (测试可置 0), 未满期快照不受 Prune 回收 (保护未落库快照与恢复前备份).
var retain = 24 * time.Hour

// waitDelay 限制 git 超时后等待子进程释放管道的时长.
var waitDelay = 5 * time.Second

var commitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Store 管理各工作空间的影子 git 仓库, 按 workspaceID 串行化快照与恢复.
type Store struct {
	GitDir func(workspaceID int64) string
	Dir    func(workspaceID int64) string
	// Ensure 在目录尚未创建时初始化工作空间 (可选), 使首轮即可打空树快照.
	Ensure func(workspaceID int64) error

	mu    sync.Mutex // 保护 locks 映射
	locks map[int64]chan struct{}
}

func (s *Store) lock(ctx context.Context, workspaceID int64) (func(), error) {
	s.mu.Lock()
	if s.locks == nil {
		s.locks = map[int64]chan struct{}{}
	}
	l := s.locks[workspaceID]
	if l == nil {
		l = make(chan struct{}, 1)
		s.locks[workspaceID] = l
	}
	s.mu.Unlock()
	select {
	case l <- struct{}{}:
		return func() { <-l }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func Available() bool {
	_, err := exec.LookPath("git")
	return err == nil
}

func (s *Store) Enabled(int64) bool { return Available() }

// git 隔离系统/全局 git 配置并放行 safe.directory (兼容容器 root 写入), 强制记录 reflog 以支持保留期.
func (s *Store) git(ctx context.Context, workspaceID int64, args ...string) (string, error) {
	return s.gitInput(ctx, workspaceID, "", args...)
}

func (s *Store) gitInput(ctx context.Context, workspaceID int64, stdin string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "safe.directory=*", "-c", "core.autocrlf=false", "-c", "core.logAllRefUpdates=always",
		"-c", "user.name=Ocellus", "-c", "user.email=ocellus@localhost"}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_DIR="+s.GitDir(workspaceID), "GIT_WORK_TREE="+s.Dir(workspaceID),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
	cmd.Dir = s.Dir(workspaceID)
	cmd.WaitDelay = waitDelay
	cmd.Stdin = strings.NewReader(stdin)
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %v: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(out.String()), nil
}

func (s *Store) prepare(ctx context.Context, workspaceID int64) error {
	gitDir := s.GitDir(workspaceID)
	_, dirErr := os.Stat(s.Dir(workspaceID))
	_, headErr := os.Stat(filepath.Join(gitDir, "HEAD"))
	if dirErr == nil && headErr == nil {
		return nil
	}
	if s.Ensure != nil {
		if err := s.Ensure(workspaceID); err != nil {
			return err
		}
	} else if dirErr != nil {
		return dirErr
	}
	if headErr == nil {
		return nil
	}
	if err := os.MkdirAll(gitDir, 0o755); err != nil {
		return err
	}
	_, err := s.git(ctx, workspaceID, "init", "-q")
	return err
}

// Snapshot 为工作目录生成快照提交; 树内容未变时复用 HEAD 提交.
func (s *Store) Snapshot(ctx context.Context, workspaceID int64, message string) (string, error) {
	if !s.Enabled(workspaceID) || !Available() {
		return "", ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := s.lock(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	defer unlock()
	return s.snapshot(ctx, workspaceID, message)
}

func (s *Store) snapshot(ctx context.Context, workspaceID int64, message string) (string, error) {
	if err := s.prepare(ctx, workspaceID); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, workspaceID, "add", "-A", "--ignore-errors", "."); err != nil {
		return "", err
	}
	tree, err := s.git(ctx, workspaceID, "write-tree")
	if err != nil {
		return "", err
	}
	// 树未变则复用 HEAD, 否则创建无父提交; 均通过 update-ref 刷新 reflog 时间戳以续期保留窗口.
	commit := ""
	if head, err := s.git(ctx, workspaceID, "rev-parse", "-q", "--verify", "HEAD^{tree}"); err == nil && head == tree {
		if commit, err = s.git(ctx, workspaceID, "rev-parse", "HEAD"); err != nil {
			return "", err
		}
	} else if commit, err = s.git(ctx, workspaceID, "commit-tree", tree, "-m", message); err != nil {
		return "", err
	}
	if _, err := s.git(ctx, workspaceID, "update-ref", "-m", message, "HEAD", commit); err != nil {
		return "", err
	}
	return commit, nil
}

// Restore 将工作目录还原至 commit (保留 .gitignore 忽略文件), 并先为当前状态生成备份快照返回以支持撤销.
func (s *Store) Restore(ctx context.Context, workspaceID int64, commit string) (string, error) {
	if !s.Enabled(workspaceID) || !Available() {
		return "", ErrUnavailable
	}
	if !commitRe.MatchString(commit) {
		return "", ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := s.lock(ctx, workspaceID)
	if err != nil {
		return "", err
	}
	defer unlock()
	if _, err := s.git(ctx, workspaceID, "cat-file", "-e", commit+"^{commit}"); err != nil {
		return "", ErrNotFound
	}
	backup, err := s.snapshot(ctx, workspaceID, "before restore")
	if err != nil {
		return "", err
	}
	// 索引已同步为备份快照, read-tree --reset -u 会清理目标快照中不存在的受跟踪文件.
	if _, err := s.git(ctx, workspaceID, "read-tree", "--reset", "-u", commit); err != nil {
		return "", err
	}
	return backup, nil
}

// Changed 返回快照 from 到 to (空串表示当前工作目录) 的变更文件列表, 至多 limit 条.
func (s *Store) Changed(ctx context.Context, workspaceID int64, from, to string, limit int) ([]string, error) {
	if !s.Enabled(workspaceID) || !Available() {
		return nil, ErrUnavailable
	}
	if !commitRe.MatchString(from) || (to != "" && !commitRe.MatchString(to)) {
		return nil, ErrNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := s.lock(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	args := []string{"diff", "--name-status", "--no-renames", from, to}
	if to == "" {
		if _, err := s.git(ctx, workspaceID, "add", "-A", "--ignore-errors", "."); err != nil {
			return nil, err
		}
		args = []string{"diff", "--name-status", "--no-renames", "--cached", from}
	}
	out, err := s.git(ctx, workspaceID, args...)
	if err != nil {
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(out, "\n") {
		if line = strings.TrimSpace(line); line != "" && len(files) < limit {
			files = append(files, line)
		}
	}
	return files, nil
}

// Discard 在工作空间锁下执行 remove, 等待在途快照或恢复完成并阻止新操作介入.
func (s *Store) Discard(workspaceID int64, remove func() error) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout+2*waitDelay)
	defer cancel()
	unlock, err := s.lock(ctx, workspaceID)
	if err != nil {
		return fmt.Errorf("wait for the checkpoint of workspace %d: %w", workspaceID, err)
	}
	defer unlock()
	return remove()
}

// Prune 在锁内同步 refs/keep/ 保护 keep 提交并裁剪过期 reflog, 随后在无锁状态下执行 git gc 回收超期无引用对象.
func (s *Store) Prune(ctx context.Context, workspaceID int64, keep []string) error {
	if !s.Enabled(workspaceID) || !Available() {
		return nil
	}
	if _, err := os.Stat(filepath.Join(s.GitDir(workspaceID), "HEAD")); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, pruneTimeout)
	defer cancel()
	unlock, err := s.lock(ctx, workspaceID)
	if err != nil {
		return err
	}
	expire, err := s.syncKeepRefs(ctx, workspaceID, keep)
	unlock()
	if err != nil {
		return err
	}
	_, err = s.git(ctx, workspaceID, "gc", "--quiet", "--prune="+expire)
	return err
}

func (s *Store) syncKeepRefs(ctx context.Context, workspaceID int64, keep []string) (string, error) {
	var ask strings.Builder
	for _, c := range keep {
		if commitRe.MatchString(c) {
			ask.WriteString(c + "\n")
		}
	}
	want := map[string]bool{}
	if ask.Len() > 0 {
		out, err := s.gitInput(ctx, workspaceID, ask.String(), "cat-file", "--batch-check=%(objectname) %(objecttype)")
		if err != nil {
			return "", err
		}
		for _, line := range strings.Split(out, "\n") {
			if name, kind, ok := strings.Cut(line, " "); ok && kind == "commit" {
				want[name] = true
			}
		}
	}
	have, err := s.git(ctx, workspaceID, "for-each-ref", "--format=%(objectname)", "refs/keep/")
	if err != nil {
		return "", err
	}
	var cmds strings.Builder
	for _, c := range strings.Fields(have) {
		if want[c] {
			delete(want, c)
		} else {
			cmds.WriteString("delete refs/keep/" + c + "\n")
		}
	}
	for c := range want {
		cmds.WriteString("create refs/keep/" + c + " " + c + "\n")
	}
	if cmds.Len() > 0 {
		if _, err := s.gitInput(ctx, workspaceID, cmds.String(), "update-ref", "--stdin"); err != nil {
			return "", err
		}
	}
	expire := "now"
	if retain > 0 {
		expire = fmt.Sprintf("%d.seconds.ago", int(retain.Seconds()))
	}
	if _, err := s.git(ctx, workspaceID, "reflog", "expire", "--expire="+expire, "--expire-unreachable="+expire, "--all"); err != nil {
		return "", err
	}
	return expire, nil
}
