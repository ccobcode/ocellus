//go:build unix

package procenv

import "syscall"

// GroupAttr 将子进程设为独立进程组组长, 便于收尾时回收整个进程组.
func GroupAttr() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setpgid: true} }

// TermGroup 向以 pid 为组长的进程组发送 SIGTERM.
func TermGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGTERM) }

// KillGroup 向以 pid 为组长的进程组发送 SIGKILL.
func KillGroup(pid int) { _ = syscall.Kill(-pid, syscall.SIGKILL) }
