package fsx

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"
)

// gitIgnored 经 git ls-files 查询 dir 下被忽略的未跟踪路径 (整目录以 "/" 结尾); 非仓库或无 git 时返回 nil.
// 宿主侧执行而仓库可能由沙箱会话写入, 命令行关闭 core.fsmonitor, 免得读索引时执行仓库配置里的命令.
func gitIgnored(ctx context.Context, dir string) []string {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", dir, "-c", "core.fsmonitor=false",
		"ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z")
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
