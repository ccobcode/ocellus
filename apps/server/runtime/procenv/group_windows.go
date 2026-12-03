//go:build windows

package procenv

import (
	"os/exec"
	"strconv"
	"syscall"
)

// GroupAttr 为子进程创建独立进程组 (CREATE_NEW_PROCESS_GROUP), 隔离宿主控制台 Ctrl+C 并便于整树回收.
func GroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// TermGroup 经 taskkill /T 请求终止 pid 及其派生进程树.
func TermGroup(pid int) { taskkill(pid, false) }

// KillGroup 经 taskkill /T /F 强制终止 pid 及其派生进程树.
func KillGroup(pid int) { taskkill(pid, true) }

func taskkill(pid int, force bool) {
	args := []string{"/T", "/PID", strconv.Itoa(pid)}
	if force {
		args = append([]string{"/F"}, args...)
	}
	kill := exec.Command("taskkill", args...)
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = kill.Run()
}
