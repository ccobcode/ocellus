package home

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// Lock 通过 dir/instance.lock 排他文件锁确保同一运行时目录仅运行单个 Ocellus 实例; 锁被占用时轮询等待直至 ctx 取消.
func Lock(ctx context.Context, dir string, interval time.Duration) (release func(), err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "instance.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err := tryLock(f)
		if err == nil {
			return func() { _ = f.Close() }, nil
		}
		if !errors.Is(err, errLocked) {
			_ = f.Close()
			return nil, fmt.Errorf("take the runtime directory's instance lock %s: %w", path, err)
		}
		slog.Warn("another Ocellus process holds the runtime directory's instance lock, waiting for it to exit", "dir", dir, "retry_in", interval)
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("stopped while waiting for the runtime directory's instance lock: %w", ctx.Err())
		case <-time.After(interval):
		}
	}
}

var errLocked = errors.New("the instance lock is taken")
