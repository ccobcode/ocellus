//go:build windows

package editor

import (
	"errors"
	"io"
	"os"
)

// accessDir 校验目录可打开并列举; Windows ACL 写权限留待实际写入时判定.
func accessDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := f.Readdirnames(1); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}
