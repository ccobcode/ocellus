//go:build unix

package main

import (
	"os"
	"syscall"
)

// restart 经 exec 原地替换当前进程 (保留 PID 与日志句柄), 令牌经环境变量传入.
func restart(exe string, args []string, token string) error {
	return syscall.Exec(exe, append([]string{exe}, args...), append(os.Environ(), envToken+"="+token))
}
