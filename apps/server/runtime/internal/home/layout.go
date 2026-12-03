package home

import "os"

// Ensure 创建运行时目录 (0700); 各领域子目录由对应模块在启动时创建.
func Ensure(dir string) error {
	return os.MkdirAll(dir, 0o700)
}
