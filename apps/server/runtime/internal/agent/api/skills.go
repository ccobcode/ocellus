package api

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// Skill 管理接口 (见 @docs/runtime/skills.md): 外部 Skill 支持增删改, 插件 Skill 只读, 项目级 Skill 附带工作空间文件路径.

type skillItem struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	WhenToUse   string   `json:"when_to_use,omitempty"`
	Scope       string   `json:"scope"`               // plugin | global | project
	Path        string   `json:"path,omitempty"`      // 仅 project 级返回 SKILL.md 绝对路径
	Overrides   bool     `json:"overrides,omitempty"` // 项目级覆盖同名全局或插件 Skill 时为 true
	Plugin      string   `json:"plugin"`
	Roles       []string `json:"roles"`
	Body        string   `json:"body"`
	Error       string   `json:"error,omitempty"` // 异常外部 Skill 的错误说明
}

// listSkills 按名排序返回 Skill 列表 (含异常全局 Skill); 指定 workspace_id 时合并项目级 Skill 并以项目级覆盖同名条目 (标记 overrides).
func (h *Handler) listSkills(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	workspaceID := q.ID("workspace_id")
	if q.Fail(w) {
		return
	}
	if workspaceID > 0 {
		if _, found := h.findWorkspace(w, r.Context(), workspaceID); !found {
			return
		}
	}
	visible := map[string][]string{}
	for _, role := range h.Catalog.Roles() {
		for _, s := range h.Catalog.SkillsFor(role, workspaceID) {
			visible[s.Name] = append(visible[s.Name], role.Name)
		}
	}
	// 合并项目级与未被覆盖的目录 Skill.
	effective := h.Catalog.ProjectSkills(workspaceID)
	local, overrides := map[string]bool{}, map[string]bool{}
	for _, s := range effective {
		local[s.Name] = true
	}
	for _, s := range h.Catalog.Skills() {
		if local[s.Name] {
			overrides[s.Name] = true
			continue
		}
		effective = append(effective, s)
	}
	out := []skillItem{}
	seen := map[string]bool{}
	for _, s := range effective {
		owner, _, ok := strings.Cut(s.Name, ":")
		if !ok {
			owner = ""
		}
		roles := visible[s.Name]
		if roles == nil {
			roles = []string{}
		}
		item := skillItem{Name: s.Name, Description: s.Description, WhenToUse: s.WhenToUse, Scope: s.Scope, Plugin: owner, Roles: roles, Body: s.Body}
		if s.Scope == skill.ScopeProject {
			item.Overrides = overrides[s.Name]
			if s.Dir != "" {
				item.Path = filepath.Join(s.Dir, skill.File)
			}
		}
		out = append(out, item)
		seen[s.Name] = true
	}
	for _, b := range h.external().Broken(seen) {
		out = append(out, skillItem{Name: b.Name, Scope: skill.ScopeGlobal, Roles: []string{}, Error: b.Problem})
	}
	slices.SortFunc(out, func(a, b skillItem) int { return strings.Compare(a.Name, b.Name) })
	httpx.OK(w, out)
}

func (h *Handler) external() skill.External { return skill.External{Dir: h.SkillsDir} }

// pluginSkill 在 name 属于只读插件 Skill 时写出 409 并返回 true.
func (h *Handler) pluginSkill(w http.ResponseWriter, name string) bool {
	if h.external().Has(name) {
		return false
	}
	if _, found := h.Catalog.Skill(name); !found {
		return false
	}
	httpx.Fail(w, http.StatusConflict, "skill.readOnly", fmt.Sprintf("skill %s comes from a plugin and is read-only", name), map[string]any{"name": name})
	return true
}

// createSkill 创建外部 Skill 目录及初始 SKILL.md.
func (h *Handler) createSkill(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	if err := h.external().Create(name, in.Description); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]string{"name": name})
}

func (h *Handler) deleteSkill(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if h.pluginSkill(w, name) {
		return
	}
	if err := h.external().Delete(name); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

func (h *Handler) listSkillFiles(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if x := h.external(); x.Has(name) {
		files, err := x.Files(name)
		if err != nil {
			apiErrors.Fail(w, err)
			return
		}
		httpx.OK(w, files)
		return
	}
	s, found := h.Catalog.Skill(name)
	if !found {
		apiErrors.Fail(w, skill.ErrNotExternal)
		return
	}
	files, err := s.Files()
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, files)
}

func (h *Handler) readSkillFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	rel, err := skill.CleanPath(r.URL.Query().Get("path"))
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	var content string
	if x := h.external(); x.Has(name) {
		content, err = x.Read(name, rel)
	} else if s, found := h.Catalog.Skill(name); found {
		if content, err = s.ReadFile(rel); err != nil {
			httpx.Fail(w, http.StatusNotFound, "file.notFound", err.Error(), nil) // 插件 Skill 不可读或非文本文件统一返回 404
			return
		}
	} else {
		err = skill.ErrNotExternal
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]string{"path": rel, "content": content})
}

// writeSkillFile 覆盖写入外部 Skill 目录下的文本文件.
func (h *Handler) writeSkillFile(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if !httpx.DecodeLimit(w, r, &in, 8*fsx.MaxPreview) {
		return
	}
	name := r.PathValue("name")
	if h.pluginSkill(w, name) {
		return
	}
	rel, err := skill.CleanPath(in.Path)
	if err == nil {
		err = h.external().Write(name, rel, in.Content)
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]any{"path": rel, "size": len(in.Content)})
}

// deleteSkillFile 删除外部 Skill 辅助文件 (禁止单独删除 SKILL.md).
func (h *Handler) deleteSkillFile(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if h.pluginSkill(w, name) {
		return
	}
	rel, err := skill.CleanPath(r.URL.Query().Get("path"))
	if err == nil {
		err = h.external().DeleteFile(name, rel)
	}
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}
