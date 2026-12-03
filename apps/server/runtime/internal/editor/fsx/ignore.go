package fsx

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// gitIgnored 经 git ls-files 查询 dir 下被忽略的未跟踪路径 (整目录以 "/" 结尾); 非仓库或无 git 时返回 nil.
func gitIgnored(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var paths []string
	for _, p := range strings.Split(string(out), "\x00") {
		if p != "" && p != "./" {
			paths = append(paths, p)
		}
	}
	return paths
}
