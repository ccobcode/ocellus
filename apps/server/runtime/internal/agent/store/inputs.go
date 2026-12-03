package store

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

const inputCols = `id, session_id, kind, role, text, sender, from_session_id, attachments, next_round, screen, prompt_hook, created_at`

func scanInput(r interface{ Scan(...any) error }) (*session.Input, error) {
	var in session.Input
	var from *int64
	var attachments, prompted []byte
	if err := r.Scan(&in.ID, &in.SessionID, &in.Kind, &in.Role, &in.Text, &in.Sender, &from, &attachments, &in.NextRound, &in.Screen, &prompted, &in.CreatedAt); err != nil {
		return nil, NotFound(err)
	}
	if from != nil {
		in.FromSessionID = *from
	}
	_ = json.Unmarshal(attachments, &in.Attachments)
	if prompted != nil {
		in.PromptHook = &session.PromptHook{}
		_ = json.Unmarshal(prompted, in.PromptHook)
	}
	return &in, nil
}

// RecordPromptHook 在未消费输入上持久化 UserPromptSubmit 结果.
func (s *Store) RecordPromptHook(ctx context.Context, inputID int64, h session.PromptHook) error {
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	_, err = s.q.ExecContext(ctx, `UPDATE agent_inputs SET prompt_hook=$2 WHERE id=$1 AND processed_at IS NULL`, inputID, raw)
	return err
}

// EnqueueInput 在单事务内写入输入, 置会话为排队运行态并向上同步状态; InputUser 同步更新 user_input_at, InputParent 置 awaited=true.
func (s *Store) EnqueueInput(ctx context.Context, in *session.Input) error {
	return s.InTx(ctx, func(tx *Tx) error {
		var from any
		if in.FromSessionID > 0 {
			from = in.FromSessionID
		}
		attachments, err := json.Marshal(in.Attachments)
		if err != nil || in.Attachments == nil {
			attachments = []byte("[]")
		}
		if in.Role == "" {
			in.Role = "user"
		}
		if err := tx.q.QueryRowContext(ctx, `
INSERT INTO agent_inputs (session_id, kind, role, text, sender, from_session_id, attachments, next_round, screen) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
RETURNING id, created_at`, in.SessionID, in.Kind, in.Role, in.Text, in.Sender, from, attachments, in.NextRound, in.Screen).Scan(&in.ID, &in.CreatedAt); err != nil {
			return err
		}
		switch in.Kind {
		case session.InputUser:
			if _, err := tx.q.ExecContext(ctx, `UPDATE agent_sessions SET user_input_at=$2 WHERE id=$1`, in.SessionID, in.CreatedAt); err != nil {
				return err
			}
		case session.InputParent:
			if _, err := tx.q.ExecContext(ctx, `UPDATE agent_sessions SET awaited=true WHERE id=$1`, in.SessionID); err != nil {
				return err
			}
		}
		tx.touch(in.SessionID, AspectQueue)
		return tx.markQueued(ctx, in.SessionID)
	})
}

// markQueued 在会话处于 none 阶段时转入 queued 并同步状态 (进行中或压缩阶段保持当前 phase).
func (tx *Tx) markQueued(ctx context.Context, id int64) error {
	if _, err := tx.q.ExecContext(ctx, `
UPDATE agent_sessions SET phase = CASE WHEN phase = 'none' THEN 'queued' ELSE phase END, updated_at=now() WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.syncStatus(ctx, id)
}

const ReadOnlyTrashed = "trashed"

// ReadOnlyReason 返回会话自身或最近只读祖先的原因代码 (回收站中返回 ReadOnlyTrashed).
func (s *Store) ReadOnlyReason(ctx context.Context, id int64) (string, error) {
	var reason string
	err := s.q.QueryRowContext(ctx, `
WITH RECURSIVE up AS (
  SELECT id, parent_session_id, read_only_reason, 0 AS depth FROM agent_sessions WHERE id=$1
  UNION ALL
  SELECT p.id, p.parent_session_id, p.read_only_reason, up.depth + 1 FROM agent_sessions p JOIN up ON p.id = up.parent_session_id
) SELECT CASE WHEN EXISTS (SELECT 1 FROM agent_sessions WHERE id=$1 AND deleted_at IS NOT NULL) THEN $2
  ELSE COALESCE((SELECT read_only_reason FROM up WHERE read_only_reason <> '' ORDER BY depth LIMIT 1), '') END`, id, ReadOnlyTrashed).Scan(&reason)
	return reason, err
}

// PeerSends 统计 from 在 window 内发往 to 的 InputPeer 条数, 以及 repeat 内内容与 text 相同的重复条数.
func (s *Store) PeerSends(ctx context.Context, from, to int64, text string, now time.Time, window, repeat time.Duration) (n, repeats int, err error) {
	err = s.q.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER (WHERE text=$4 AND created_at > $6) FROM agent_inputs
WHERE session_id=$2 AND kind=$3 AND from_session_id=$1 AND created_at > $5`, from, to, session.InputPeer, text, now.Add(-window), now.Add(-repeat)).Scan(&n, &repeats)
	return n, repeats, err
}

type EnqueueResult int

const (
	Enqueued EnqueueResult = iota
	// RefusedStopping: 目标会话或其祖先处于 stop 流程.
	RefusedStopping
	// RefusedReadOnly: 目标会话 (或祖先) 只读或在回收站中.
	RefusedReadOnly
	// RefusedBusy: 目标会话存在进行中轮次或排队任务 (仅 EnqueueWhenIdle/WhenIdle 返回).
	RefusedBusy
)

// EnqueueInputActiveWith 在写事务内校验会话非停止且非只读后依次执行 also (可选) 与 EnqueueInput; also 失败则整体回滚.
func (s *Store) EnqueueInputActiveWith(ctx context.Context, in *session.Input, also func(ctx context.Context, tx *Store) error) (EnqueueResult, error) {
	return s.enqueueChecked(ctx, in, false, also)
}

// EnqueueWhenIdle 仅在会话空闲 (非 running, 非停止, 非只读) 时入队, 否则返回对应拒绝原因.
func (s *Store) EnqueueWhenIdle(ctx context.Context, in *session.Input) (EnqueueResult, error) {
	return s.enqueueChecked(ctx, in, true, nil)
}

// WhenIdle 在写事务内校验会话空闲且可写后执行 act, 与会话开跑互斥串行.
func (s *Store) WhenIdle(ctx context.Context, sessionID int64, act func(ctx context.Context, tx *Tx) error) (EnqueueResult, error) {
	return s.checked(ctx, sessionID, true, act)
}

func (s *Store) enqueueChecked(ctx context.Context, in *session.Input, idleOnly bool, also func(ctx context.Context, tx *Store) error) (EnqueueResult, error) {
	return s.checked(ctx, in.SessionID, idleOnly, func(ctx context.Context, tx *Tx) error {
		if also != nil {
			if err := also(ctx, tx.Store); err != nil {
				return err
			}
		}
		return tx.EnqueueInput(ctx, in)
	})
}

// checked 在 schema 写锁事务内完成状态校验并执行 act.
func (s *Store) checked(ctx context.Context, sessionID int64, idleOnly bool, act func(ctx context.Context, tx *Tx) error) (EnqueueResult, error) {
	res := Enqueued
	err := s.InTx(ctx, func(tx *Tx) error {
		var stopping, readOnly, trashed bool
		var status session.Status
		if err := tx.q.QueryRowContext(ctx, `SELECT stop_kind <> '', read_only_reason <> '', deleted_at IS NOT NULL, status FROM agent_sessions WHERE id=$1`,
			sessionID).Scan(&stopping, &readOnly, &trashed, &status); err != nil {
			return NotFound(err)
		}
		if trashed { // 回收站标记覆盖整棵树, 受写锁保护与 TrashIfIdle 串行
			res = RefusedReadOnly
			return nil
		}
		if idleOnly && status == session.Running {
			res = RefusedBusy
			return nil
		}
		if !stopping {
			// 祖先处于 stop 流程时同样拒绝, 防止已停子会话被重新激活
			if err := tx.q.QueryRowContext(ctx, `
WITH RECURSIVE up AS (
  SELECT id, parent_session_id FROM agent_sessions WHERE id=$1
  UNION ALL
  SELECT p.id, p.parent_session_id FROM agent_sessions p JOIN up ON p.id = up.parent_session_id
) SELECT EXISTS (SELECT 1 FROM agent_sessions a JOIN up ON a.id = up.id WHERE a.stop_kind <> ''),
         EXISTS (SELECT 1 FROM agent_sessions a JOIN up ON a.id = up.id WHERE a.read_only_reason <> '')`, sessionID).Scan(&stopping, &readOnly); err != nil {
				return err
			}
		}
		if stopping {
			res = RefusedStopping
			return nil
		}
		if readOnly {
			res = RefusedReadOnly
			return nil
		}
		return act(ctx, tx)
	})
	return res, err
}

func (s *Store) PeekInput(ctx context.Context, sessionID int64) (*session.Input, error) {
	return scanInput(s.q.QueryRowContext(ctx,
		`SELECT `+inputCols+` FROM agent_inputs WHERE session_id=$1 AND processed_at IS NULL ORDER BY id LIMIT 1`, sessionID))
}

func (s *Store) QueuedInputs(ctx context.Context, sessionID int64) ([]*session.Input, error) {
	return s.inputs(ctx, `SELECT `+inputCols+` FROM agent_inputs WHERE session_id=$1 AND processed_at IS NULL ORDER BY id`, sessionID)
}

func (s *Store) inputs(ctx context.Context, query string, args ...any) ([]*session.Input, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*session.Input{}
	for rows.Next() {
		in, err := scanInput(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, rows.Err()
}

// MarkInputProcessed 幂等标记输入已处理, 已被处理时返回 false.
func (s *Store) MarkInputProcessed(ctx context.Context, id int64) (bool, error) {
	ids, err := s.touchReturned(ctx, AspectQueue, `UPDATE agent_inputs SET processed_at=now() WHERE id=$1 AND processed_at IS NULL RETURNING session_id`, id)
	return len(ids) > 0, err
}

// DiscardInputs 作废会话未处理输入; keepUser 为 true 时保留 InputUser.
func (s *Store) DiscardInputs(ctx context.Context, sessionID int64, keepUser bool) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_inputs SET processed_at=now()
WHERE session_id=$1 AND processed_at IS NULL AND NOT ($2 AND kind=$3)`, sessionID, keepUser, session.InputUser)
	if err == nil {
		s.touch(sessionID, AspectQueue)
	}
	return err
}

// CancelInput 作废指定会话的一条未处理输入, 已消费或不存在时返回 false.
func (s *Store) CancelInput(ctx context.Context, sessionID, inputID int64) (bool, error) {
	ids, err := s.touchReturned(ctx, AspectQueue, `UPDATE agent_inputs SET processed_at=now()
WHERE id=$1 AND session_id=$2 AND processed_at IS NULL RETURNING session_id`, inputID, sessionID)
	return len(ids) > 0, err
}

// CutInInput 将指定会话的一条未处理 NextRound 输入转为当前轮插队, 未命中返回 false.
func (s *Store) CutInInput(ctx context.Context, sessionID, inputID int64) (bool, error) {
	ids, err := s.touchReturned(ctx, AspectQueue, `UPDATE agent_inputs SET next_round=false
WHERE id=$1 AND session_id=$2 AND processed_at IS NULL AND next_round RETURNING session_id`, inputID, sessionID)
	return len(ids) > 0, err
}

// CutInInputs 将会话全部未处理 NextRound 输入转为插队, 返回更新条数.
func (s *Store) CutInInputs(ctx context.Context, sessionID int64) (int64, error) {
	ids, err := s.touchReturned(ctx, AspectQueue, `UPDATE agent_inputs SET next_round=false
WHERE session_id=$1 AND processed_at IS NULL AND next_round RETURNING session_id`, sessionID)
	return int64(len(ids)), err
}
