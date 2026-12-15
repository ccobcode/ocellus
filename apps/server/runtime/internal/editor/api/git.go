package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 源代码管理接口: 仅操作工作空间目录对应的 git 仓库, 在工作空间执行环境中运行 git (无 git 返回 503).

type gitRepo struct {
	Root string `json:"root"`
	Name string `json:"name"`
}

// git 返回工作空间用于执行 git 的命令入口 (沙箱模式在容器内运行, 无沙箱时走宿主机).
func (h *Handler) git(id int64) gitx.Exec {
	box, err := h.Workspace.Box(id)
	switch {
	case err != nil:
		return func(context.Context, sandbox.Cmd) (sandbox.Output, error) { return sandbox.Output{ExitCode: -1}, err }
	case box == nil:
		return sandbox.Host
	}
	return box.Exec
}

// gitRepos 按工作空间目录顺序解析去重后的仓库根列表.
func (h *Handler) gitRepos(ctx context.Context, workspaceID int64) []gitRepo {
	paths, _, _ := h.WorkspaceDirectory(workspaceID)
	x := h.git(workspaceID)
	repos := []gitRepo{}
	for _, folder := range paths {
		root, err := gitx.Toplevel(ctx, x, folder)
		if err != nil || slices.ContainsFunc(repos, func(r gitRepo) bool { return r.Root == root }) {
			continue
		}
		repos = append(repos, gitRepo{Root: root, Name: filepath.Base(root)})
	}
	return repos
}

// repo 校验工作空间与仓库归属, 失败时写出错误响应.
func (h *Handler) repo(w http.ResponseWriter, r *http.Request, root string) (int64, string, bool) {
	id, good := h.workspaceID(w, r)
	if !good {
		return 0, "", false
	}
	root = filepath.Clean(strings.TrimSpace(root))
	for _, repo := range h.gitRepos(r.Context(), id) {
		if repo.Root == root {
			return id, root, true
		}
	}
	httpx.Fail(w, http.StatusBadRequest, "git.notRepo", "not a repository of this workspace", nil)
	return 0, "", false
}

// gitPaths 校验相对仓库根的路径参数 (命令中置于 -- 之后按字面解析): 拒绝绝对路径与 "..",
// 免得 untracked=1 的 diff --no-index 读到仓库外文件.
func gitPaths(w http.ResponseWriter, paths []string) bool {
	for _, p := range paths {
		if strings.TrimSpace(p) == "" || !filepath.IsLocal(p) {
			httpx.Fail(w, http.StatusBadRequest, "git.badPath", fmt.Sprintf("invalid path: %q", p), map[string]any{"path": p})
			return false
		}
	}
	return true
}

func (h *Handler) listGitRepos(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	httpx.OK(w, h.gitRepos(r.Context(), id))
}

func (h *Handler) gitStatus(w http.ResponseWriter, r *http.Request) {
	id, root, good := h.repo(w, r, r.URL.Query().Get("repo"))
	if !good {
		return
	}
	h.writeGitStatus(w, r, id, root)
}

func (h *Handler) writeGitStatus(w http.ResponseWriter, r *http.Request, id int64, root string) {
	s, err := h.Status.Read(r.Context(), id, root, func(ctx context.Context) (*gitx.Status, error) { return gitx.ReadStatus(ctx, h.git(id), root) })
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, s)
}

// gitDiff 返回文件统一差异: staged=1 对比暂存区与 HEAD, untracked=1 对比空文件, 缺省对比工作区与暂存区.
func (h *Handler) gitDiff(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id, root, good := h.repo(w, r, q.Get("repo"))
	if !good || !gitPaths(w, []string{q.Get("path")}) {
		return
	}
	diff, truncated, err := gitx.Diff(r.Context(), h.git(id), root, q.Get("path"), q.Get("staged") == "1", q.Get("untracked") == "1")
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]any{"diff": diff, "truncated": truncated})
}

// gitBaseLimit 为编辑器行级改动标记的基准文件大小上限.
const gitBaseLimit = 2 << 20

// gitBase 返回编辑器改动标记基准: 定位最深匹配仓库, 返回暂存区内容 (超限时 Content 为 nil), 跟踪状态与忽略状态.
func (h *Handler) gitBase(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	path := filepath.Clean(r.URL.Query().Get("path"))
	if !filepath.IsAbs(path) {
		httpx.Fail(w, http.StatusBadRequest, "git.badPath", fmt.Sprintf("invalid path: %q (write an absolute path)", path), map[string]any{"path": path})
		return
	}
	type base struct {
		Repo    string  `json:"repo"`
		Path    string  `json:"path"`
		Tracked bool    `json:"tracked"`
		Ignored bool    `json:"ignored"`
		Content *string `json:"content"`
	}
	var root, rel string
	for _, repo := range h.gitRepos(r.Context(), id) {
		if p, err := filepath.Rel(repo.Root, path); err == nil && filepath.IsLocal(p) && len(repo.Root) > len(root) {
			root, rel = repo.Root, filepath.ToSlash(p)
		}
	}
	if root == "" {
		httpx.OK(w, base{})
		return
	}
	out := base{Repo: root, Path: rel}
	x := h.git(id)
	content, err := gitx.Run(r.Context(), x, root, gitx.LocalTimeout, "show", ":"+rel)
	if err == nil {
		if len(content) <= gitBaseLimit {
			text := string(content)
			out.Content = &text
		}
		out.Tracked = true
	} else if ignored, err := gitx.Run(r.Context(), x, root, gitx.LocalTimeout, "ls-files", "--others", "--ignored", "--exclude-standard", "--", rel); err == nil && len(ignored) > 0 {
		out.Ignored = true
	}
	httpx.OK(w, out)
}

func (h *Handler) gitBranches(w http.ResponseWriter, r *http.Request) {
	id, root, good := h.repo(w, r, r.URL.Query().Get("repo"))
	if !good {
		return
	}
	branches, err := gitx.Branches(r.Context(), h.git(id), root)
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, branches)
}

var errBadGitRequest = errors.New("invalid git request")

type gitRequestError struct{ key, msg string }

func (e *gitRequestError) Error() string                      { return e.msg }
func (e *gitRequestError) Is(target error) bool               { return target == errBadGitRequest }
func (e *gitRequestError) ErrorKey() (string, map[string]any) { return e.key, nil }

func badGitRequest(key, msg string) error { return &gitRequestError{key, msg} }

type gitAction struct {
	Repo      string   `json:"repo"`
	Paths     []string `json:"paths"`
	Untracked []string `json:"untracked"`
	Message   string   `json:"message"`
	Branch    string   `json:"branch"`
	Action    string   `json:"action"`
}

func (h *Handler) gitWrite(w http.ResponseWriter, r *http.Request, fn func(ctx context.Context, x gitx.Exec, root string, in gitAction) error) {
	var in gitAction
	if !httpx.Decode(w, r, &in) {
		return
	}
	id, root, good := h.repo(w, r, in.Repo)
	if !good || !gitPaths(w, in.Paths) || !gitPaths(w, in.Untracked) {
		return
	}
	err := fn(r.Context(), h.git(id), root, in)
	h.Workspace.FilesChanged(id) // 失败的操作可能已部分修改工作区, 统一通知变更
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	h.writeGitStatus(w, r, id, root)
}

func (h *Handler) gitStage(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		_, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, append([]string{"add", "-A", "--"}, in.Paths...)...)
		return err
	})
}

// gitUnstage 取消暂存: 存在 HEAD 时用 git restore --staged, 尚无提交时回退 git rm --cached.
func (h *Handler) gitUnstage(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		paths := in.Paths
		if len(paths) == 0 {
			paths = []string{"."}
		}
		if _, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, "rev-parse", "--verify", "-q", "HEAD"); err != nil {
			_, err = gitx.Run(ctx, x, root, gitx.LocalTimeout, append([]string{"rm", "--cached", "-r", "-q", "--"}, paths...)...)
			return err
		}
		_, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, append([]string{"restore", "--staged", "--"}, paths...)...)
		return err
	})
}

// gitDiscard 丢弃工作区改动: 已跟踪文件恢复工作树, 未跟踪文件经 git clean 删除.
func (h *Handler) gitDiscard(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		if len(in.Paths) > 0 {
			if _, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, append([]string{"restore", "--worktree", "--"}, in.Paths...)...); err != nil {
				return err
			}
		}
		if len(in.Untracked) > 0 {
			if _, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, append([]string{"clean", "-f", "-q", "--"}, in.Untracked...)...); err != nil {
				return err
			}
		}
		return nil
	})
}

func (h *Handler) gitCommit(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		msg := strings.TrimSpace(in.Message)
		if msg == "" {
			return badGitRequest("git.emptyMessage", "commit message is empty")
		}
		_, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, "commit", "-m", msg)
		return err
	})
}

func (h *Handler) gitCheckout(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		branch := strings.TrimSpace(in.Branch)
		if branch == "" || strings.HasPrefix(branch, "-") {
			return badGitRequest("git.badBranch", "branch name is invalid")
		}
		_, err := gitx.Run(ctx, x, root, gitx.LocalTimeout, "switch", branch)
		return err
	})
}

// gitSync 执行 fetch/pull/push; 无上游分支的 push 自动将 origin 设为上游.
func (h *Handler) gitSync(w http.ResponseWriter, r *http.Request) {
	h.gitWrite(w, r, func(ctx context.Context, x gitx.Exec, root string, in gitAction) error {
		var args []string
		switch in.Action {
		case "fetch":
			args = []string{"fetch", "--prune"}
		case "pull":
			args = []string{"pull"}
		case "push":
			args = []string{"push"}
			if s, err := gitx.ReadStatus(ctx, x, root); err == nil && s.Upstream == "" && !s.Detached {
				args = []string{"push", "--set-upstream", "origin", "HEAD"}
			}
		default:
			return badGitRequest("git.badAction", "action is one of fetch, pull and push")
		}
		_, err := gitx.Run(ctx, x, root, gitx.NetworkTimeout, args...)
		return err
	})
}
