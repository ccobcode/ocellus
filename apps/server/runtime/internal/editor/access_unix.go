//go:build unix

package editor

import "golang.org/x/sys/unix"

// accessDir 校验进程对目录具有读, 写与进入权限.
func accessDir(dir string) error { return unix.Access(dir, unix.R_OK|unix.W_OK|unix.X_OK) }
