package api

import (
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// memoryScope 解析 ?workspace_id= (省略为全局 0, 指定时校验工作空间存在).
func (h *Handler) memoryScope(w http.ResponseWriter, r *http.Request) (int64, bool) {
	q := httpx.Query(r)
	id := q.ID("workspace_id")
	if q.Fail(w) {
		return 0, false
	}
	if id == 0 {
		return 0, true
	}
	return id, h.requireWorkspace(w, r.Context(), id)
}

func (h *Handler) listMemories(w http.ResponseWriter, r *http.Request) {
	id, good := h.memoryScope(w, r)
	if !good {
		return
	}
	list, err := h.Memories.List(id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, list)
}
func (h *Handler) saveMemory(w http.ResponseWriter, r *http.Request) {
	id, good := h.memoryScope(w, r)
	if !good {
		return
	}
	var in struct {
		Content  string `json:"content"`
		Revision string `json:"revision"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	file, err := h.Memories.Save(id, r.PathValue("name"), in.Content, in.Revision)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, file)
}
func (h *Handler) deleteMemory(w http.ResponseWriter, r *http.Request) {
	id, good := h.memoryScope(w, r)
	if !good {
		return
	}
	var in struct {
		Revision string `json:"revision"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if err := h.Memories.Delete(id, r.PathValue("name"), in.Revision); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}
