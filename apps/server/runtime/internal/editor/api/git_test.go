package api

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

// 源代码管理: 仓库只认工作空间文件夹所在的仓库; 状态, 暂存, 提交, 取消暂存, 差异, 丢弃与切换分支都在那个仓库里做, 写完返回最新状态.
func TestGitRoutesWorkInTheWorkspaceRepository(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo, plain := t.TempDir(), t.TempDir()
	repo, _ = filepath.EvalSymlinks(repo)
	gitIn(t, repo, "init", "-q", "-b", "main")
	gitIn(t, repo, "config", "user.name", "t")
	gitIn(t, repo, "config", "user.email", "t@example.com")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(t, repo, "add", "a.txt")
	gitIn(t, repo, "commit", "-q", "-m", "first")
	sub := filepath.Join(repo, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	h := gitHandler(sub, repo, plain)
	status := func(body string) gitx.Status {
		t.Helper()
		var env struct{ Data gitx.Status }
		if err := json.Unmarshal([]byte(body), &env); err != nil {
			t.Fatalf("%v: %s", err, body)
		}
		return env.Data
	}
	q := "repo=" + repo

	w := do(h, "GET", "/workspaces/1/git/repos", "")
	if w.Code != 200 || strings.Count(w.Body.String(), `"root"`) != 1 || !strings.Contains(w.Body.String(), `"root":"`+repo+`"`) {
		t.Fatalf("同一个仓库只列一次, 不是仓库的文件夹不列: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "GET", "/workspaces/1/git/status?repo="+plain, ""); w.Code != 400 {
		t.Fatalf("不是这个工作空间的仓库 400: %d %s", w.Code, w.Body.String())
	}

	os.WriteFile(filepath.Join(repo, "a.txt"), []byte("two\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "b.txt"), []byte("new\n"), 0o644)
	s := status(do(h, "GET", "/workspaces/1/git/status?"+q, "").Body.String())
	if s.Branch != "main" || len(s.Changes) != 1 || s.Changes[0].Path != "a.txt" || len(s.Untracked) != 1 || s.Untracked[0].Path != "b.txt" {
		t.Fatalf("status: %+v", s)
	}
	if w := do(h, "GET", "/workspaces/1/git/diff?"+q+"&path=a.txt", ""); !strings.Contains(w.Body.String(), `-one\n+two`) {
		t.Fatalf("工作区的差异: %s", w.Body.String())
	}
	if w := do(h, "GET", "/workspaces/1/git/diff?"+q+"&path=b.txt&untracked=1", ""); !strings.Contains(w.Body.String(), `+new`) {
		t.Fatalf("未跟踪文件的差异: %s", w.Body.String())
	}
	// 越出仓库的路径 (.., 绝对路径) 直接 400, untracked 的 --no-index 也读不到仓库外文件
	for _, p := range []string{"../outside.txt", "/etc/hosts"} {
		if w := do(h, "GET", "/workspaces/1/git/diff?"+q+"&path="+url.QueryEscape(p)+"&untracked=1", ""); w.Code != 400 {
			t.Fatalf("越界路径 %q: %d %s", p, w.Code, w.Body)
		}
	}

	s = status(do(h, "POST", "/workspaces/1/git/stage", `{"repo":"`+repo+`","paths":["a.txt","b.txt"]}`).Body.String())
	if len(s.Staged) != 2 || len(s.Changes) != 0 || len(s.Untracked) != 0 {
		t.Fatalf("暂存之后: %+v", s)
	}
	s = status(do(h, "POST", "/workspaces/1/git/unstage", `{"repo":"`+repo+`","paths":["b.txt"]}`).Body.String())
	if len(s.Staged) != 1 || len(s.Untracked) != 1 {
		t.Fatalf("取消暂存 b.txt: %+v", s)
	}
	if w := do(h, "POST", "/workspaces/1/git/commit", `{"repo":"`+repo+`","message":"  "}`); w.Code != 400 {
		t.Fatalf("空的提交说明 400: %d %s", w.Code, w.Body.String())
	}
	s = status(do(h, "POST", "/workspaces/1/git/commit", `{"repo":"`+repo+`","message":"second"}`).Body.String())
	if len(s.Staged) != 0 || len(s.Untracked) != 1 {
		t.Fatalf("提交之后: %+v", s)
	}
	s = status(do(h, "POST", "/workspaces/1/git/discard", `{"repo":"`+repo+`","untracked":["b.txt"]}`).Body.String())
	if len(s.Untracked) != 0 {
		t.Fatalf("丢弃未跟踪的文件: %+v", s)
	}
	if _, err := os.Stat(filepath.Join(repo, "b.txt")); !os.IsNotExist(err) {
		t.Fatalf("未跟踪的文件应已删掉: %v", err)
	}
	os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("skip.log\n"), 0o644)
	os.WriteFile(filepath.Join(repo, "skip.log"), []byte("x\n"), 0o644)
	base := func(path string) string { return do(h, "GET", "/workspaces/1/git/base?path="+path, "").Body.String() }
	if b := base(filepath.Join(repo, "a.txt")); !strings.Contains(b, `"tracked":true`) || !strings.Contains(b, `"content":"two\n"`) || !strings.Contains(b, `"path":"a.txt"`) {
		t.Fatalf("跟踪着的文件: 基准是暂存区里的版本: %s", b)
	}
	if b := base(filepath.Join(repo, "c.txt")); !strings.Contains(b, `"tracked":false`) || !strings.Contains(b, `"ignored":false`) {
		t.Fatalf("未跟踪的文件: %s", b)
	}
	if b := base(filepath.Join(repo, "..dots.txt")); !strings.Contains(b, `"repo":"`+repo+`"`) || !strings.Contains(b, `"path":"..dots.txt"`) {
		t.Fatalf("名字以 .. 开头的文件也在仓库里: %s", b)
	}
	if b := base(filepath.Join(repo, "skip.log")); !strings.Contains(b, `"ignored":true`) {
		t.Fatalf("被忽略的文件: %s", b)
	}
	if b := base(filepath.Join(plain, "x.txt")); !strings.Contains(b, `"repo":""`) {
		t.Fatalf("不在仓库里: %s", b)
	}
	if w := do(h, "GET", "/workspaces/1/git/base?path=relative.txt", ""); w.Code != 400 {
		t.Fatalf("相对路径 400: %d", w.Code)
	}

	gitIn(t, repo, "branch", "feature")
	if w := do(h, "GET", "/workspaces/1/git/branches?"+q, ""); !strings.Contains(w.Body.String(), `["main","feature"]`) {
		t.Fatalf("本地分支, 当前的在前: %s", w.Body.String())
	}
	if s := status(do(h, "POST", "/workspaces/1/git/checkout", `{"repo":"`+repo+`","branch":"feature"}`).Body.String()); s.Branch != "feature" {
		t.Fatalf("切到 feature: %+v", s)
	}
	if out, err := gitx.Run(context.Background(), sandbox.Host, repo, gitx.LocalTimeout, "log", "--format=%s"); err != nil || !strings.HasPrefix(string(out), "second") {
		t.Fatalf("提交记录: %v %s", err, out)
	}
}

// 请求里的路径按字面认: 丢弃 app/[id].tsx 只删它, 不当通配符连带 app/i.tsx 与 app/d.tsx; 以 - 开头的文件照常暂存.
func TestGitPathsAreLiteral(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	repo := t.TempDir()
	repo, _ = filepath.EvalSymlinks(repo)
	gitIn(t, repo, "init", "-q", "-b", "main")
	if err := os.MkdirAll(filepath.Join(repo, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"app/[id].tsx", "app/i.tsx", "app/d.tsx", "-notes.md"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h := gitHandler(repo)
	if w := do(h, "POST", "/workspaces/1/git/discard", `{"repo":"`+repo+`","untracked":["app/[id].tsx"]}`); w.Code != 200 {
		t.Fatalf("discard: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(repo, "app/[id].tsx")); !os.IsNotExist(err) {
		t.Fatalf("app/[id].tsx should be gone: %v", err)
	}
	for _, name := range []string{"app/i.tsx", "app/d.tsx"} {
		if _, err := os.Stat(filepath.Join(repo, name)); err != nil {
			t.Fatalf("discarding app/[id].tsx removed %s", name)
		}
	}
	w := do(h, "POST", "/workspaces/1/git/stage", `{"repo":"`+repo+`","paths":["-notes.md"]}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"staged":[{"path":"-notes.md"`) {
		t.Fatalf("stage -notes.md: %d %s", w.Code, w.Body.String())
	}
}
