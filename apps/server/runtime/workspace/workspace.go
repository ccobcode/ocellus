// Package workspace 是沙箱容器辅助程序 (cmd/ocellus-workspace) 的最小入口, 仅引入远程执行层.
package workspace

import (
	"context"
	"io"

	"github.com/ccobcode/ocellus/runtime/internal/editor/remote"
)

// Serve 从 in 读取单个请求并将响应写入 out.
func Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	return remote.Serve(ctx, in, out)
}
