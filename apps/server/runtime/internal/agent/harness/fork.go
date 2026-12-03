package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/checkpoint"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

var (
	ErrBadForkPoint  = errors.New("only a point before one of the user's inputs can be forked from")
	ErrWorkspaceBusy = errors.New("a session or a background shell is running in the workspace; restore the files after they stop")
	// ErrNoCheckpoint 表示检查点不可用或目标提交不存在.
	ErrNoCheckpoint = errors.New("no such checkpoint")
	ErrNotLastInput = errors.New("only the last of the user's inputs can be rewritten")
)

// Fork 从顶层会话分叉新会话, 复制模型配置, 历史与检查点记录 (不改文件, 不复制步骤/子会话/shell/用量, 跳过 SessionStart).
// before 为 -1 时复制全部已结束轮次, 否则截断至指定用户输入 seq 前.
func (h *Harness) Fork(ctx context.Context, id int64, before int) (*session.Session, error) {
	if h.isClosed() {
		return nil, ErrClosed
	}
	src, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if src.ParentSessionID != nil {
		return nil, ErrNotTopLevel
	}
	cut := before
	if before < 0 {
		if cut, err = h.st.NextSeq(ctx, id); err != nil {
			return nil, err
		}
		if src.InRound() { // 排除进行中的轮次
			if start, err := h.st.RoundStart(ctx, id, src.Round); err == nil {
				cut = start
			} else if !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		}
	} else {
		human, err := h.st.IsHumanInput(ctx, id, before)
		if errors.Is(err, store.ErrNotFound) || (err == nil && !human) {
			return nil, ErrBadForkPoint
		}
		if err != nil {
			return nil, err
		}
	}
	title := strings.TrimSpace(src.Title)
	if title == "" {
		title = fmt.Sprintf("会话 #%d", src.ID)
	}
	ss := forkOf(src, title+" (分叉)")
	err = h.st.InTx(ctx, func(tx *store.Tx) error {
		if err := tx.CreateSession(ctx, ss); err != nil {
			return err
		}
		_, err := tx.CopyHistory(ctx, id, ss.ID, cut)
		return err
	})
	if err != nil {
		return nil, err
	}
	return ss, nil
}

func forkOf(src *session.Session, title string) *session.Session {
	return &session.Session{WorkspaceID: src.WorkspaceID, Role: src.Role, Title: title, Status: session.Stopped,
		Model: src.Model, Thinking: src.Thinking, Effort: src.Effort}
}

type RewriteParams struct {
	Seq    int
	Text   string
	Screen string
}

// Rewrite 改写顶层会话最后一条用户输入: 在原会话空闲行锁内原子完成校验 (空闲且 Seq 为末条用户输入), 截断分叉, 沿用原附件入队新输入并归档原会话.
func (h *Harness) Rewrite(ctx context.Context, id int64, p RewriteParams) (*session.Session, error) {
	if h.isClosed() {
		return nil, ErrClosed
	}
	screen, err := checkScreen(session.InputUser, "", p.Screen)
	if err != nil {
		return nil, err
	}
	src, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if src.ParentSessionID != nil {
		return nil, ErrNotTopLevel
	}
	if _, ok := h.catalog.Role(src.Role); !ok {
		return nil, fmt.Errorf("%w: Role %q", ErrRoleGone, src.Role)
	}
	if src.ReadOnlyReason != "" {
		return nil, fmt.Errorf("%w: %s", ErrReadOnly, src.ReadOnlyReason)
	}
	if last, err := h.st.LastHumanInput(ctx, id); errors.Is(err, store.ErrNotFound) || (err == nil && last != p.Seq) {
		return nil, ErrNotLastInput
	} else if err != nil {
		return nil, err
	}
	m, err := h.st.MessageAt(ctx, id, p.Seq)
	if err != nil {
		return nil, err
	}
	attachments, err := h.checkAttachments(ctx, src, attachedPaths(m))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(p.Text) == "" && len(attachments) == 0 {
		return nil, ErrEmptyInput
	}
	var ss *session.Session
	res, err := h.st.WhenIdle(ctx, id, func(ctx context.Context, tx *store.Tx) error {
		last, err := tx.LastHumanInput(ctx, id)
		if errors.Is(err, store.ErrNotFound) || (err == nil && last != p.Seq) {
			return ErrNotLastInput
		}
		if err != nil {
			return err
		}
		cur, err := tx.Session(ctx, id) // 持锁重读最新标题与模型配置
		if err != nil {
			return err
		}
		ss = forkOf(cur, cur.Title)
		if err := tx.CreateSession(ctx, ss); err != nil {
			return err
		}
		if _, err := tx.CopyHistory(ctx, id, ss.ID, p.Seq); err != nil {
			return err
		}
		if cur.TitleManual && cur.Title != "" {
			if err := tx.SetTitle(ctx, ss.ID, cur.Title); err != nil {
				return err
			}
			ss.TitleManual = true
		}
		if err := tx.EnqueueInput(ctx, &session.Input{SessionID: ss.ID, Kind: session.InputUser, Text: p.Text, Sender: "api",
			Attachments: attachments, Screen: screen}); err != nil {
			return err
		}
		return tx.SetArchived(ctx, id, true)
	})
	if err != nil {
		return nil, err
	}
	switch res {
	case store.RefusedBusy:
		return nil, ErrBusy
	case store.RefusedStopping:
		return nil, ErrStopping
	case store.RefusedReadOnly:
		return nil, h.readOnlyErr(ctx, id)
	}
	ss.Status = session.Running // 与 EnqueueInput 事务内状态同步
	h.wake(ss.ID)
	return ss, nil
}

// Checkpoints 列出会话各轮开始时记录的工作空间检查点.
func (h *Harness) Checkpoints(ctx context.Context, id int64) ([]Checkpoint, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if h.checkpts != nil && !h.checkpts.Enabled(s.WorkspaceID) {
		return []store.Checkpoint{}, nil
	}
	return h.st.Checkpoints(ctx, id)
}

// RestoreFiles 仅将工作空间文件恢复至指定检查点 (不改对话), 恢复前先创建当前状态备份快照并返回; 工作空间忙碌时返回 ErrWorkspaceBusy.
func (h *Harness) RestoreFiles(ctx context.Context, id int64, commit string) (string, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return "", err
	}
	if h.checkpts == nil || !h.checkpts.Enabled(s.WorkspaceID) {
		return "", ErrNoCheckpoint
	}
	busy, err := h.st.WorkspaceBusy(ctx, s.WorkspaceID)
	if err != nil {
		return "", err
	}
	if busy {
		return "", ErrWorkspaceBusy
	}
	backup, err := h.checkpts.Restore(ctx, s.WorkspaceID, commit)
	if errors.Is(err, checkpoint.ErrUnavailable) || errors.Is(err, checkpoint.ErrNotFound) {
		return "", fmt.Errorf("%w: %v", ErrNoCheckpoint, err)
	}
	return backup, err
}

// FilesChangedSince 列出工作空间自 commit 起的变更文件 (每行 "状态<Tab>路径", 上限 limit).
func (h *Harness) FilesChangedSince(ctx context.Context, id int64, commit string, limit int) ([]string, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	if h.checkpts == nil || !h.checkpts.Enabled(s.WorkspaceID) {
		return nil, ErrNoCheckpoint
	}
	files, err := h.checkpts.Changed(ctx, s.WorkspaceID, commit, "", limit)
	if errors.Is(err, checkpoint.ErrUnavailable) || errors.Is(err, checkpoint.ErrNotFound) {
		return nil, fmt.Errorf("%w: %v", ErrNoCheckpoint, err)
	}
	return files, err
}
