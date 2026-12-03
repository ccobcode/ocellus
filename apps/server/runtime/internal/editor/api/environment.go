package api

import (
	"github.com/ccobcode/ocellus/runtime/httpx"
	"net/http"

	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

func (h *Handler) getWorkspaceEnv(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	v, err := h.WorkspaceEnv(r.Context(), id)
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, v)
}

func (h *Handler) saveWorkspaceEnv(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Env *string `json:"env"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	if err := h.SaveWorkspaceEnv(r.Context(), id, in.Env); err != nil {
		editorErrors.Fail(w, err)
		return
	}
	h.getWorkspaceEnv(w, r)
}

func (h *Handler) getWorkspaceEnvironment(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	v, err := h.WorkspaceEnvironment(r.Context(), id)
	if err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, v)
}

func (h *Handler) saveWorkspaceEnvironment(w http.ResponseWriter, r *http.Request) {
	var in workspace.EnvironmentOverride
	if !httpx.Decode(w, r, &in) {
		return
	}
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	if err := h.SaveWorkspaceEnvironment(r.Context(), id, in); err != nil {
		editorErrors.Fail(w, err)
		return
	}
	h.getWorkspaceEnvironment(w, r)
}

// rebuildSandbox 销毁当前沙箱容器以便按最新设置重建, 保留工作空间文件.
func (h *Handler) rebuildSandbox(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	if err := h.Workspace.Rebuild(r.Context(), id); err != nil {
		editorErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]bool{"rebuilt": true})
}
