package harness

import (
	"context"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 回收站软删除顶层会话整棵子树 (只读, 默认列表隐藏, 定时不触发, 满 store.TrashRetention 由装配方彻底删除).

// Trash 停止顶层会话整棵子树并在确认全停后标记移入回收站 (见 store.MarkRemoval, store.TrashIfIdle); 后台退避重试至完成, 重启后自动续做.
// 已在回收站中幂等返回; 非顶层会话返回 ErrNotTopLevel.
func (h *Harness) Trash(ctx context.Context, id int64) error {
	c, err := h.startTrash(ctx, id)
	if err != nil || c == nil {
		return err
	}
	return c.wait(ctx)
}

// startTrash 启动或合并移入回收站的后台命令; 已在回收站中返回 nil.
func (h *Harness) startTrash(ctx context.Context, id int64) (*command, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if s.ParentSessionID != nil {
		return nil, ErrNotTopLevel
	}
	if s.DeletedAt != nil {
		return nil, nil
	}
	return h.once(commandKey{opTrash, id}, &command{}, func(*command) bool { return true }, h.stopThen(id, store.RemovalTrash, func() error {
		return h.st.TrashIfIdle(background(), id)
	}))
}

// Restore 恢复回收站中的顶层会话整棵子树; 非回收站会话幂等返回, 非顶层会话返回 ErrNotTopLevel.
func (h *Harness) Restore(ctx context.Context, id int64) error {
	if h.isClosed() {
		return ErrClosed
	}
	if err := h.requireTopLevel(ctx, id); err != nil {
		return err
	}
	if err := h.st.Untrash(ctx, id); err != nil {
		return err
	}
	return nil
}
