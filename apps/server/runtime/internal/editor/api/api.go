// Package api 是 editor 领域的 HTTP 入口 (挂载于 /api/v1/editor), 鉴权由外层路由统一完成.
package api

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"slices"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/gitx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// Handler 是 editor 领域的 HTTP 入口, 依赖由装配根注入.
type Handler struct {
	LookupWorkspace          func(ctx context.Context, workspaceID int64) (bool, error)
	Workspace                *workspace.Provider
	WorkspaceEnv             func(ctx context.Context, workspaceID int64) (workspace.WorkspaceEnv, error)
	SaveWorkspaceEnv         func(ctx context.Context, workspaceID int64, env *string) error
	WorkspaceEnvironment     func(ctx context.Context, workspaceID int64) (workspace.EnvironmentView, error)
	SaveWorkspaceEnvironment func(ctx context.Context, workspaceID int64, ov workspace.EnvironmentOverride) error
	WorkspaceDirectory       func(workspaceID int64) (paths []string, chosen, exists bool)
	SetWorkspaceDirectory    func(ctx context.Context, workspaceID int64, paths []string) ([]string, error)
	CheckDirectory           func(path string) (string, error)
	Closing                  <-chan struct{} // 停机信号, 用于收尾终端等长连接
	Status                   *gitx.StatusCache
}

const (
	defaultSearchLimit = 8
	maxSearchLimit     = 50
)

func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()
	h.Register(mux)
	return mux
}

func (h *Handler) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /workspaces/{id}/files", h.listFiles)
	mux.HandleFunc("GET /workspaces/{id}/files/search", h.searchFiles)
	mux.HandleFunc("POST /workspaces/{id}/files", h.createFile)
	mux.HandleFunc("GET /workspaces/{id}/file", h.readFile)
	mux.HandleFunc("PUT /workspaces/{id}/file", h.writeFile)
	mux.HandleFunc("DELETE /workspaces/{id}/file", h.deleteFile)
	mux.HandleFunc("POST /workspaces/{id}/move", h.moveFile)
	mux.HandleFunc("POST /workspaces/{id}/upload", h.uploadFiles)
	mux.HandleFunc("GET /workspaces/{id}/raw", h.rawFile)
	mux.HandleFunc("GET /workspaces/{id}/download", h.downloadFile)
	mux.HandleFunc("GET /workspaces/{id}/terminal", h.terminal)
	mux.HandleFunc("GET /workspaces/{id}/env", h.getWorkspaceEnv)
	mux.HandleFunc("PUT /workspaces/{id}/env", h.saveWorkspaceEnv)
	mux.HandleFunc("GET /workspaces/{id}/environment", h.getWorkspaceEnvironment)
	mux.HandleFunc("PUT /workspaces/{id}/environment", h.saveWorkspaceEnvironment)
	mux.HandleFunc("POST /workspaces/{id}/sandbox/rebuild", h.rebuildSandbox)
	mux.HandleFunc("GET /workspaces/{id}/git/repos", h.listGitRepos)
	mux.HandleFunc("GET /workspaces/{id}/git/status", h.gitStatus)
	mux.HandleFunc("GET /workspaces/{id}/git/diff", h.gitDiff)
	mux.HandleFunc("GET /workspaces/{id}/git/branches", h.gitBranches)
	mux.HandleFunc("GET /workspaces/{id}/git/base", h.gitBase)
	mux.HandleFunc("POST /workspaces/{id}/git/stage", h.gitStage)
	mux.HandleFunc("POST /workspaces/{id}/git/unstage", h.gitUnstage)
	mux.HandleFunc("POST /workspaces/{id}/git/discard", h.gitDiscard)
	mux.HandleFunc("POST /workspaces/{id}/git/commit", h.gitCommit)
	mux.HandleFunc("POST /workspaces/{id}/git/checkout", h.gitCheckout)
	mux.HandleFunc("POST /workspaces/{id}/git/sync", h.gitSync)
	mux.HandleFunc("GET /workspaces/{id}/directory", h.getWorkspaceDirectory)
	mux.HandleFunc("POST /workspaces/{id}/directory", h.initializeWorkspaceDirectory)
	mux.HandleFunc("PUT /workspaces/{id}/directory", h.setWorkspaceDirectory)
	mux.HandleFunc("GET /directories", h.listDirectories)
	mux.HandleFunc("POST /directories/check", h.checkDirectory)
}

// FileErrors 映射 fsx 文件错误 (404/409/413/400), 供文件区与 Agent Skill 编辑接口共用.
var FileErrors = httpx.Errors{
	{Err: fs.ErrNotExist, Status: http.StatusNotFound, Key: "file.notFound"},
	{Err: fsx.ErrNotExist, Status: http.StatusNotFound, Key: "file.notFound"},
	{Err: fsx.ErrExist, Status: http.StatusConflict, Key: "file.exists"},
	{Err: fsx.ErrTooLarge, Status: http.StatusRequestEntityTooLarge, Key: "file.tooLarge"},
	{Err: fsx.ErrOutside, Status: http.StatusBadRequest, Key: "file.outside"},
	{Err: fsx.ErrInvalid, Status: http.StatusBadRequest, Key: "file.invalid"},
}

// editorErrors 在 FileErrors 基础上扩展 gitx, 工作空间目录与执行环境错误映射.
var editorErrors = append(slices.Clone(FileErrors),
	httpx.Error{Err: gitx.ErrUnavailable, Status: http.StatusServiceUnavailable, Key: "git.unavailable"},
	httpx.Error{Err: gitx.ErrGit, Status: http.StatusBadRequest, Key: "git.failed"},
	httpx.Error{Err: errBadGitRequest, Status: http.StatusBadRequest, Key: "git.badRequest"},
	httpx.Error{Err: workspace.ErrInvalidDirectory, Status: http.StatusBadRequest, Key: "directory.invalid"},
	httpx.Error{Err: workspace.ErrWorkspaceBusy, Status: http.StatusConflict, Key: "workspace.busy"},
	httpx.Error{Err: workspace.ErrInvalidEnvironment, Status: http.StatusBadRequest, Key: "environment.invalid", Detail: true},
	httpx.Error{Err: context.DeadlineExceeded, Status: http.StatusGatewayTimeout, Key: "timeout"},
)

func (h *Handler) workspaceID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return 0, false
	}
	if !h.findWorkspace(w, r.Context(), id) {
		return 0, false
	}
	return id, true
}

func (h *Handler) findWorkspace(w http.ResponseWriter, ctx context.Context, workspaceID int64) bool {
	if workspaceID <= 0 {
		httpx.Required(w, "workspace_id")
		return false
	}
	exists, err := h.LookupWorkspace(ctx, workspaceID)
	if err != nil {
		httpx.Internal(w, err)
		return false
	}
	if !exists {
		httpx.Fail(w, http.StatusNotFound, "workspace.notFound", fmt.Sprintf("workspace #%d does not exist", workspaceID), map[string]any{"id": workspaceID})
		return false
	}
	return true
}
