package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// ---- 会话删除: 回收站, 恢复与彻底删除 ----
// 默认移入回收站 (7 天后后台自动清理), purge=true 立即彻底删除.
// 团队会话可停止或彻底删除 (Automator 在快照中见其 deleted 后自行接替); 移入回收站, 归档, 改名与改写重发返回 409.

func (h *Handler) deleteSession(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	q := httpx.Query(r)
	purge := q.Bool("purge")
	if q.Fail(w) {
		return
	}
	ctx := r.Context()
	if !purge && h.refuseTeamSession(w, ctx, id, "trash") {
		return
	}
	if purge {
		if err := h.Harness.Delete(ctx, id); err != nil {
			apiErrors.Fail(w, err)
			return
		}
		httpx.OK(w, nil)
		return
	}
	if err := h.Harness.Trash(ctx, id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	h.writeSession(w, ctx, id)
}

func (h *Handler) restoreSession(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.Harness.Restore(r.Context(), id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	h.writeSession(w, r.Context(), id)
}

// refuseTeamSession 拒绝针对团队会话 (含子会话) 的 archive, trash, rename 或 rewrite 操作并返回 409.
func (h *Handler) refuseTeamSession(w http.ResponseWriter, ctx context.Context, id int64, what string) bool {
	o, err := h.Engine.OwnerOf(ctx, id)
	if err != nil {
		apiErrors.Fail(w, err)
		return true
	}
	if o == nil {
		return false
	}
	team := o.TeamName
	if team == "" {
		team = o.AutomatorID
	}
	past := map[string]string{"archive": "archived", "trash": "moved to the trash", "rename": "renamed", "rewrite": "rewritten"}[what]
	httpx.Fail(w, http.StatusConflict, "session.ownedBy."+what,
		fmt.Sprintf("session #%d belongs to team %s and can't be %s", id, team, past),
		map[string]any{"id": id, "team": team, "team_id": o.TeamID, "automator": o.AutomatorID})
	return true
}
