package api

import (
	"context"
	"net/http/httptest"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// workspaces 是测试用的 LookupWorkspace: 只认得这几个工作空间.
func workspaces(ids ...int64) func(context.Context, int64) (bool, error) {
	return func(_ context.Context, id int64) (bool, error) { return slices.Contains(ids, id), nil }
}

// gitHandler 是源代码管理用例的 Handler: 工作空间 1 (另有工作空间 9) 的文件夹是 dirs, git 在宿主机上跑 (没有执行环境),
// git 操作之后状态的缓存失效 (同装配根).
func gitHandler(dirs ...string) *Handler {
	status := &gitx.StatusCache{}
	return &Handler{
		LookupWorkspace:    workspaces(9, 1),
		Workspace:          &workspace.Provider{Changed: status.Dirty},
		WorkspaceDirectory: func(int64) ([]string, bool, bool) { return dirs, true, true },
		Status:             status,
	}
}

func do(h *Handler, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	w := httptest.NewRecorder()
	h.Routes().ServeHTTP(w, req)
	return w
}
