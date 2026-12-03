package harness

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// beforeCompact 截断至首条 /compact 输入, 保证 /compact 独立执行且其后输入顺延至下轮.
func beforeCompact(ins []*session.Input) []*session.Input {
	for i, in := range ins {
		if in.Kind == session.InputCompact {
			return ins[:i]
		}
	}
	return ins
}

// compact 独立于轮执行手动 /compact: 占用执行名额并受轮超时约束; 完成后消费输入并结束压缩阶段 (失败则广播提示).
// stop 中断由 stop 收尾, 进程关闭时保留输入由启动后重做.
func (u *unit) compact(s *session.Session, in *session.Input, r *role.Role) bool {
	h := u.h
	ctx, cancel := context.WithCancelCause(background())
	defer cancel(nil)
	u.setCancel(cancel)
	defer u.setCancel(nil)
	if err := u.takeSlot(ctx); err != nil {
		return !h.isClosed()
	}
	defer u.giveSlot()
	if err := h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "compaction begin"); err != nil {
			return err
		}
		return tx.BeginCompaction(background(), s.ID)
	}); err != nil {
		if errors.Is(err, store.ErrStopping) || errors.Is(err, errCutOff) {
			return true
		}
		u.fail(err)
		return false
	}
	tctx, tcancel := context.WithTimeout(ctx, h.roundTimeout(r))
	defer tcancel()
	failure := u.runCompact(tctx, s, r, in.Text)
	if h.isClosed() || errors.Is(context.Cause(ctx), loop.ErrStop) {
		return !h.isClosed()
	}
	if err := h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "compaction end"); err != nil {
			return err
		}
		if _, err := tx.MarkInputProcessed(background(), in.ID); err != nil {
			return err
		}
		return tx.EndCompaction(background(), s.ID)
	}); errors.Is(err, errCutOff) {
		return true
	} else if err != nil {
		slog.Error("mark the /compact input processed", "session", s.ID, "err", err)
		u.fail(err) // 保持压缩阶段, 退避后重试
		return false
	}
	if failure != nil {
		h.say(compactionFailed(s.ID, failure))
	}
	return true
}

func (u *unit) runCompact(ctx context.Context, s *session.Session, r *role.Role, instructions string) (failure error) {
	h := u.h
	defer func() {
		if p := recover(); p != nil { // 恢复 panic 以保证正常退出压缩阶段
			slog.Error("panic recovered while compacting", "session", s.ID, "panic", p)
			failure = fmt.Errorf("internal error: %v", p)
		}
	}()
	spec, err := u.buildSpec(ctx, s, r, nil)
	if err != nil {
		return err
	}
	spec.Hooks = loopHooks{h: h, s: s, manual: true, instructions: instructions}
	spec.OnCompact = func(seq int, m loop.Message) error { return u.persistCompaction(s, seq, m, "manual", instructions) }
	return loop.Compact(ctx, spec, instructions)
}
