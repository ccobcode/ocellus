package fsx

import (
	"errors"
	"io/fs"
)

// ErrChanged 表示跨步改写期间目标文件已被修改 (见 remote.Root.Rewrite).
var ErrChanged = errors.New("the file changed while it was being rewritten")

// 宿主机与沙箱容器间按错误类别编解码, 还原后保留 errors.Is 语义.
var kinds = []struct {
	kind string
	err  error
}{
	{"notexist", ErrNotExist}, {"exist", ErrExist}, {"toolarge", ErrTooLarge}, {"outside", ErrOutside},
	{"invalid", ErrInvalid}, {"changed", ErrChanged}, {"permission", fs.ErrPermission},
}

func KindOf(err error) string {
	if IsNotExist(err) {
		return "notexist"
	}
	for _, k := range kinds {
		if errors.Is(err, k.err) {
			return k.kind
		}
	}
	return ""
}

// ErrorOf 按类别与原文还原错误, 保留 errors.Is 与 ErrInvalid 的词表键.
func ErrorOf(kind, msg string) error {
	if kind == "invalid" {
		return &invalidError{msg}
	}
	for _, k := range kinds {
		if k.kind == kind {
			return &wireError{msg: msg, kind: k.err}
		}
	}
	return errors.New(msg)
}

type wireError struct {
	msg  string
	kind error
}

func (e *wireError) Error() string { return e.msg }
func (e *wireError) Is(target error) bool {
	return target == e.kind || (e.kind == ErrNotExist && target == fs.ErrNotExist)
}
