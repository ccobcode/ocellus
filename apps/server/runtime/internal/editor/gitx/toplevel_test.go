package gitx

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 仓库根照调用方的写法给出: 子目录往上数, 经符号链接进来的保留链接, 大小写不敏感的文件系统上换了大小写的保留原样;
// 指进仓库中间的符号链接拼不出仓库根, 用 git 报的根.
func TestToplevelKeepsTheCallersSpelling(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	tmp := t.TempDir()
	repo := filepath.Join(tmp, "Repo")
	if err := os.MkdirAll(filepath.Join(repo, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	ctx := context.Background()
	check := func(dir, want string) {
		t.Helper()
		got, err := Toplevel(ctx, sandbox.Host, dir)
		if err != nil || got != want {
			t.Fatalf("Toplevel(%s) = %q, %v; want %q", dir, got, err, want)
		}
	}
	check(filepath.Join(repo, "sub"), repo)

	link := filepath.Join(tmp, "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	check(filepath.Join(link, "sub"), link)

	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	mid := filepath.Join(tmp, "mid")
	if err := os.Symlink(filepath.Join(repo, "sub"), mid); err != nil {
		t.Fatal(err)
	}
	check(mid, real)

	lower := filepath.Join(tmp, strings.ToLower("Repo"))
	a, errA := os.Stat(lower)
	b, errB := os.Stat(repo)
	if errA != nil || errB != nil || !os.SameFile(a, b) {
		t.Log("case-sensitive file system: skipping the case check")
		return
	}
	check(filepath.Join(lower, "sub"), lower)
}
