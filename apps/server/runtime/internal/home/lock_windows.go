//go:build windows

package home

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLock 非阻塞获取 f 首字节的排他 LockFileEx 锁, 已被占用时返回 errLocked.
func tryLock(f *os.File) error {
	var ol windows.Overlapped
	err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &ol)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return errLocked
	}
	return err
}
