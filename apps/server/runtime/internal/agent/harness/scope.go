package harness

import (
	"context"

	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// sessionRole 返回会话绑定的 Role (经作用域回调调整); Role 缺失时 ok 为 false.
func (h *Harness) sessionRole(ctx context.Context, s *session.Session) (*role.Role, bool) {
	r, ok := h.catalog.Role(s.Role)
	if !ok || h.scope == nil {
		return r, ok
	}
	return h.scope(ctx, s, r), true
}
