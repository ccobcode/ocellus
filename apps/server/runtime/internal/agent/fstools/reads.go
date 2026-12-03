package fstools

import (
	"context"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

var (
	errNotRead  = errors.New("File has not been read yet. Read it first before writing to it.")
	errModified = errors.New("File has been modified since read, either by the user or by a linter. Read it again before attempting to write it.")
)

// 先读后写校验: Write 与 Edit 修改已有文件前比对会话最近一次读取或写入的整份内容摘要 (tool.Env.LastSeen), 新建文件直接放行.

func checkSeen(ctx context.Context, env tool.Env, at fsx.Spot, old []byte) error {
	sum, ok, err := env.LastSeen(ctx, at.Path())
	switch {
	case err != nil:
		return err
	case !ok:
		return errNotRead
	case sum != fsx.SumOf(old).Hex():
		return errModified
	}
	return nil
}

func seenFile(at fsx.Spot, sum fsx.Sum) *tool.Seen {
	return &tool.Seen{Path: at.Path(), Sum: sum.Hex()}
}
