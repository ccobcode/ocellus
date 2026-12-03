//go:build unix

package fsx

import (
	"io/fs"
	"syscall"
)

// os.Root 附加打开标志: O_NONBLOCK 与 O_DIRECTORY 防止命名管道阻塞; O_NOFOLLOW 路径见 dirh_unix.go.
const (
	oNonblock  = syscall.O_NONBLOCK
	oDirectory = syscall.O_DIRECTORY
)

func linkCount(st fs.FileInfo) uint64 {
	if s, ok := st.Sys().(*syscall.Stat_t); ok {
		return uint64(s.Nlink)
	}
	return 0
}
