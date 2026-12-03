package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

// teamCallTimeout 为查询团队模板与提示词分层的插件调用超时.
const teamCallTimeout = 10 * time.Second

// ---- Automator 的团队模板 ----

// listAutomators 返回已声明的 Automator 列表 (支持 q, limit, team 与 ids 筛选).
func (h *Handler) listAutomators(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	f, team := parseOptionFilter(q), q.Bool("team")
	if q.Fail(w) {
		return
	}
	infos, locale := h.Engine.Automators(), contrib.RequestLocale(r)
	for i := range infos {
		h.localize(infos[i].ID, locale, &infos[i].Name, &infos[i].Description)
	}
	ids := strings.Split(q.Get("ids"), ",")
	infos = slices.DeleteFunc(infos, func(a automator.AutomatorInfo) bool {
		return (team && !a.Team) || (q.Has("ids") && !slices.Contains(ids, a.ID))
	})
	httpx.OK(w, filterOptions(infos, f, func(a automator.AutomatorInfo) []string { return []string{a.Name, a.ID} }))
}

// teamTemplates 查询 Automator 职能与模板列表 (非开发者模式隐藏 Role 提示词).
func (h *Handler) teamTemplates(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), teamCallTimeout)
	defer cancel()
	t, err := h.Engine.TeamTemplates(ctx, r.PathValue("automatorID"))
	h.hideTeamPrompts(t)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, t)
}

// ---- 编辑团队模板 ----
// 透传插件 team.template.* JSON; 写操作引发清单变化时由插件宿主在返回前重读并重装配.

const templateEditTimeout = 30 * time.Second

// teamTemplate 读取模板可编辑定义 (透传 team.template.get).
func (h *Handler) teamTemplate(w http.ResponseWriter, r *http.Request) {
	h.templateCall(w, r, http.StatusOK, teamCallTimeout, "get", map[string]any{"template": r.PathValue("template")})
}

// createTeamTemplate 新建或复制模板 (含非空 from 时调用 team.template.copy, 否则调用 team.template.save create=true).
func (h *Handler) createTeamTemplate(w http.ResponseWriter, r *http.Request) {
	body, good := decodeObject(w, r)
	if !good {
		return
	}
	var from, label string
	if json.Unmarshal(body["from"], &from) == nil && from != "" {
		params := map[string]any{"from": from}
		if json.Unmarshal(body["label"], &label) == nil {
			params["label"] = label
		}
		h.templateCall(w, r, http.StatusCreated, templateEditTimeout, "copy", params)
		return
	}
	h.templateCall(w, r, http.StatusCreated, templateEditTimeout, "save", map[string]any{"template": body, "create": true})
}

// saveTeamTemplate 更新模板 (强制以路径 template 覆盖 body.id, 调用 team.template.save create=false).
func (h *Handler) saveTeamTemplate(w http.ResponseWriter, r *http.Request) {
	body, good := decodeObject(w, r)
	if !good {
		return
	}
	body["id"], _ = json.Marshal(r.PathValue("template"))
	h.templateCall(w, r, http.StatusOK, templateEditTimeout, "save", map[string]any{"template": body, "create": false})
}

// deleteTeamTemplate 删除模板 (调用 team.template.delete).
func (h *Handler) deleteTeamTemplate(w http.ResponseWriter, r *http.Request) {
	h.templateCall(w, r, http.StatusOK, templateEditTimeout, "delete", map[string]any{"template": r.PathValue("template")})
}

func (h *Handler) templateCall(w http.ResponseWriter, r *http.Request, status int, timeout time.Duration, op string, params map[string]any) {
	out, err := h.editTemplate(r.Context(), timeout, r.PathValue("automatorID"), op, params)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.Status(w, status, out)
}

// editTemplate 限时调用 team.template.<op>, 将插件返回的 4xx CallError 包装为 pluginAnswer 透传文案.
func (h *Handler) editTemplate(ctx context.Context, timeout time.Duration, automatorID, op string, params map[string]any) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := h.Engine.TeamTemplateCall(ctx, automatorID, op, params)
	var ce *contrib.CallError
	if errors.As(err, &ce) && ce.HTTPStatus() != http.StatusBadGateway {
		return out, pluginAnswer{ce}
	}
	return out, err
}

// pluginAnswer 透传插件 4xx 业务错误状态码与本地化消息.
type pluginAnswer struct{ *contrib.CallError }

func (a pluginAnswer) ErrorKey() (string, map[string]any) {
	return "plugin.answer", map[string]any{"message": a.Message}
}

// decodeObject 解码非空 JSON 对象请求体, 否则返回 400.
func decodeObject(w http.ResponseWriter, r *http.Request) (map[string]json.RawMessage, bool) {
	var body map[string]json.RawMessage
	if !httpx.Decode(w, r, &body) {
		return nil, false
	}
	if body == nil {
		httpx.Fail(w, http.StatusBadRequest, "request.badBody", "the request body must be a JSON object", nil)
		return nil, false
	}
	return body, true
}

// ---- Role 的提示词分层 ----

// promptLayers 按系统提示组装顺序返回 Role 在工作空间内的提示词分层 (可选 ?template=):
// 依次为宿主 Core 层, 各插件公共说明 (common:<plugin>) 及 Role 所属插件的 role.layers (角色不存在 404, 插件失败 502).
func (h *Handler) promptLayers(w http.ResponseWriter, r *http.Request) {
	id, good := h.workspaceID(w, r)
	if !good {
		return
	}
	name := r.PathValue("role")
	rl, found := h.Catalog.Role(name)
	if !found {
		httpx.Fail(w, http.StatusNotFound, "role.notFound", fmt.Sprintf("no role %q", name), map[string]any{"role": name})
		return
	}
	out := []contrib.PromptLayer{{Key: "core", Title: "Core", Editable: true, Text: h.Harness.CorePrompt(rl)}}
	ctx, cancel := context.WithTimeout(r.Context(), teamCallTimeout)
	defer cancel()
	template := strings.TrimSpace(r.URL.Query().Get("template"))
	more, err := h.Catalog.RoleLayers(ctx, id, template, name)
	if err != nil {
		httpx.Fail(w, http.StatusBadGateway, "role.layersFailed", fmt.Sprintf("the plugin could not give the prompt layers of %s: %v", name, err), map[string]any{"role": name})
		return
	}
	plugin, _, pluginRole := strings.Cut(name, ":")
	if pluginRole {
		for i := range more {
			more[i].Title = "Plugins." + plugin + " · " + more[i].Title
		}
	}
	roleIncluded := false
	for _, p := range h.Catalog.PluginPrompts() {
		out = append(out, contrib.PromptLayer{Key: "common:" + p.Plugin, Title: "Plugins." + p.Plugin, Source: p.Plugin + ":manifest.agent.prompt", Text: p.Text})
		if pluginRole && p.Plugin == plugin {
			out = append(out, more...)
			roleIncluded = true
		}
	}
	if !roleIncluded {
		out = append(out, more...)
	}
	httpx.OK(w, out)
}
