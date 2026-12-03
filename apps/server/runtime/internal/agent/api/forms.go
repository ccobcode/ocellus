package api

import (
	"cmp"
	"fmt"
	"net/http"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// 表单会话接口 (见 @docs/runtime/roles.md#表单-role): 表单提交后经 PATCH /sessions/{id} 归档标记为已消费.

const formStart = "Fill in the form: hand items in with FormAdd as you find them, then call FormDone."

// startForm 启动表单会话 (返回 201); 非表单 Role 返回 400, 声明 Alone 且同工作空间已有未停止会话时返回 409.
func (h *Handler) startForm(w http.ResponseWriter, r *http.Request) {
	var in struct {
		WorkspaceID int64  `json:"workspace_id"`
		Role        string `json:"role"`
		Input       string `json:"input"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), in.WorkspaceID); !found {
		return
	}
	ro, valid := h.formRole(w, in.Role)
	if !valid {
		return
	}
	s, err := h.Harness.CreateSession(r.Context(), harness.CreateParams{WorkspaceID: in.WorkspaceID, Role: ro.Name, Alone: ro.Form.Alone,
		Input: cmp.Or(strings.TrimSpace(in.Input), formStart), Sender: "api"})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	f, err := h.Harness.Form(r.Context(), s.ID)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, http.StatusCreated, f)
}

// latestForm 返回指定工作空间与表单 Role 最近一次会话的表单; 不存在或已归档时返回 null.
func (h *Handler) latestForm(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	workspaceID := q.ID("workspace_id")
	if q.Fail(w) {
		return
	}
	if _, found := h.findWorkspace(w, r.Context(), workspaceID); !found {
		return
	}
	ro, valid := h.formRole(w, q.Get("role"))
	if !valid {
		return
	}
	list, err := h.Harness.Sessions(r.Context(), harness.ListFilter{WorkspaceID: workspaceID, TopLevel: true, Role: ro.Name,
		ByUserInput: true, Limit: 1})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	if len(list) == 0 || list[0].ArchivedAt != nil {
		httpx.OK(w, nil)
		return
	}
	h.writeForm(w, r, list[0].ID)
}

func (h *Handler) getForm(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	h.writeForm(w, r, id)
}

func (h *Handler) writeForm(w http.ResponseWriter, r *http.Request, id int64) {
	f, err := h.Harness.Form(r.Context(), id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, f)
}

// formRole 校验并返回表单 Role, 否则写出 400.
func (h *Handler) formRole(w http.ResponseWriter, name string) (*contrib.Role, bool) {
	name = strings.TrimSpace(name)
	if ro, found := h.Catalog.Role(name); found && ro.Form != nil {
		return ro, true
	}
	httpx.Fail(w, http.StatusBadRequest, "form.notFormRole", fmt.Sprintf("%q is not a form Role", name), map[string]any{"role": name})
	return nil, false
}

// hiddenRoles 返回非开发者模式下在会话列表与流中隐藏的表单 Role.
func (h *Handler) hiddenRoles() []string {
	if h.Developer {
		return nil
	}
	return contrib.FormRoles(h.Catalog.Roles())
}
