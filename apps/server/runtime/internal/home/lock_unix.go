//go:build unix

package home

import (
	"errors"
	"os"
	"syscall"
)

// tryLock 非阻塞获取 f 的排他 flock, 已被占用时返回 errLocked.
func tryLock(f *os.File) error {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return errLocked
	}
	return err
}
