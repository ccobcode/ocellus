package api

import (
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
)

// 开发者模式 (OCELLUS_DEVELOPER, 见 @docs/runtime/facade.md) 控制提示词与开发者指令访问:
// 关闭时受限接口 (会话透视与上下文, 模型调用与请求重建, Role 提示词分层, 团队模板的读取/新建/复制/保存)
// 与非 user 角色输入返回 403, 其余接口剥离提示词原文 (Role 列表 prompt, 团队专家 prompt, 失败请求 RequestBody).

// developerOnly 仅在开发者模式开启时放行, 否则返回 403.
func (h *Handler) developerOnly(why refusal, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !h.Developer {
			why.fail(w)
			return
		}
		next(w, r)
	}
}

type refusal struct{ key, message string }

func (f refusal) fail(w http.ResponseWriter) {
	httpx.Fail(w, http.StatusForbidden, f.key, f.message, nil)
}

var (
	developerToView = refusal{"developer.toView", "only in developer mode"}
	developerToEdit = refusal{"developer.toEdit", "work teams are edited only in developer mode"}
	developerToSay  = refusal{"developer.toSay", "developer instructions are sent only in developer mode"}
)

// hideTeamPrompts 在非开发者模式下清除模板中各 Role 的叠加提示词.
func (h *Handler) hideTeamPrompts(t *automator.TeamTemplates) {
	if h.Developer || t == nil {
		return
	}
	for i := range t.Templates {
		for j := range t.Templates[i].Roles {
			t.Templates[i].Roles[j].Prompt = ""
		}
	}
}
