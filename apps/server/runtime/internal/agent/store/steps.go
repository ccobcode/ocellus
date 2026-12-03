package store

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

const stepCols = `session_id, id, subject, description, active_form, status, blocks, blocked_by, created_at, updated_at, owner, metadata`

func scanStep(r interface{ Scan(...any) error }) (*session.Step, error) {
	var t session.Step
	var blocks, blockedBy, metadata []byte
	if err := r.Scan(&t.SessionID, &t.ID, &t.Subject, &t.Description, &t.ActiveForm, &t.Status, &blocks, &blockedBy, &t.CreatedAt, &t.UpdatedAt, &t.Owner, &metadata); err != nil {
		return nil, NotFound(err)
	}
	_ = json.Unmarshal(metadata, &t.Metadata)
	if t.Metadata == nil {
		t.Metadata = map[string]any{}
	}
	_ = json.Unmarshal(blocks, &t.Blocks)
	_ = json.Unmarshal(blockedBy, &t.BlockedBy)
	if t.Blocks == nil {
		t.Blocks = []int{}
	}
	if t.BlockedBy == nil {
		t.BlockedBy = []int{}
	}
	return &t, nil
}

// CreateStep 在写事务内递增会话 step_seq 分配单调序号并新增计划项.
func (s *Store) CreateStep(ctx context.Context, t *session.Step) error {
	return s.InTx(ctx, func(tx *Tx) error {
		if err := tx.q.QueryRowContext(ctx, `UPDATE agent_sessions SET step_seq=step_seq+1 WHERE id=$1 RETURNING step_seq`, t.SessionID).Scan(&t.ID); err != nil {
			return NotFound(err)
		}
		if t.Metadata == nil {
			t.Metadata = map[string]any{}
		}
		metadata, _ := json.Marshal(t.Metadata)
		blocks, _ := json.Marshal(nonNil(t.Blocks))
		blockedBy, _ := json.Marshal(nonNil(t.BlockedBy))
		return tx.q.QueryRowContext(ctx, `
INSERT INTO agent_steps (session_id, id, subject, description, active_form, status, blocks, blocked_by, owner, metadata)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
RETURNING created_at, updated_at`,
			t.SessionID, t.ID, t.Subject, t.Description, t.ActiveForm, cmp.Or(t.Status, session.StepPending), blocks, blockedBy, t.Owner, metadata).
			Scan(&t.CreatedAt, &t.UpdatedAt)
	})
}

func (s *Store) Step(ctx context.Context, sessionID int64, id int) (*session.Step, error) {
	return scanStep(s.q.QueryRowContext(ctx, `SELECT `+stepCols+` FROM agent_steps WHERE session_id=$1 AND id=$2`, sessionID, id))
}

func (s *Store) Steps(ctx context.Context, sessionID int64) ([]*session.Step, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+stepCols+` FROM agent_steps WHERE session_id=$1 ORDER BY id`, sessionID)
	return Collect(nil, rows, err, scanStep)
}

func (s *Store) SaveStep(ctx context.Context, t *session.Step) error {
	metadata, _ := json.Marshal(t.Metadata)
	blocks, _ := json.Marshal(nonNil(t.Blocks))
	blockedBy, _ := json.Marshal(nonNil(t.BlockedBy))
	res, err := s.q.ExecContext(ctx, `
UPDATE agent_steps SET subject=$3, description=$4, active_form=$5, status=$6, blocks=$7, blocked_by=$8, owner=$9, metadata=$10, updated_at=now()
WHERE session_id=$1 AND id=$2`, t.SessionID, t.ID, t.Subject, t.Description, t.ActiveForm, t.Status, blocks, blockedBy, t.Owner, metadata)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// StepPatch 仅更新非 nil 字段; Metadata 按键合并, 值为 nil 时删除对应键.
type StepPatch struct {
	Subject, Description, ActiveForm, Status, Owner *string
	Metadata                                        map[string]any
	AddBlocks, AddBlockedBy                         []int
}

// UpdateStep 在写事务内更新步骤字段并双向维护 blocks/blocked_by 依赖.
func (s *Store) UpdateStep(ctx context.Context, sessionID int64, id int, patch StepPatch) error {
	return s.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.Session(ctx, sessionID); err != nil {
			return err
		}
		t, err := tx.Step(ctx, sessionID, id)
		if err != nil {
			return err
		}
		if patch.Subject != nil {
			t.Subject = *patch.Subject
		}
		if patch.Description != nil {
			t.Description = *patch.Description
		}
		if patch.ActiveForm != nil {
			t.ActiveForm = *patch.ActiveForm
		}
		if patch.Status != nil {
			t.Status = *patch.Status
		}
		if patch.Owner != nil {
			t.Owner = *patch.Owner
		}
		for key, value := range patch.Metadata {
			if value == nil {
				delete(t.Metadata, key)
			} else {
				t.Metadata[key] = value
			}
		}
		touched := map[int]*session.Step{id: t}
		other := func(n int) (*session.Step, error) {
			if n == id {
				return nil, fmt.Errorf("a step cannot depend on itself")
			}
			if item, ok := touched[n]; ok {
				return item, nil
			}
			item, err := tx.Step(ctx, sessionID, n)
			if err != nil {
				return nil, err
			}
			touched[n] = item
			return item, nil
		}
		for _, n := range patch.AddBlocks {
			item, err := other(n)
			if err != nil {
				return err
			}
			if !slices.Contains(t.Blocks, n) {
				t.Blocks = append(t.Blocks, n)
			}
			if !slices.Contains(item.BlockedBy, id) {
				item.BlockedBy = append(item.BlockedBy, id)
			}
		}
		for _, n := range patch.AddBlockedBy {
			item, err := other(n)
			if err != nil {
				return err
			}
			if !slices.Contains(t.BlockedBy, n) {
				t.BlockedBy = append(t.BlockedBy, n)
			}
			if !slices.Contains(item.Blocks, id) {
				item.Blocks = append(item.Blocks, id)
			}
		}
		for _, item := range touched {
			if err := tx.SaveStep(ctx, item); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteStep 在写事务内删除步骤并清除其余步骤中的引用, step_seq 保持递增不回收.
func (s *Store) DeleteStep(ctx context.Context, sessionID int64, id int) error {
	return s.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.Session(ctx, sessionID); err != nil {
			return err
		}
		if _, err := tx.Step(ctx, sessionID, id); err != nil {
			return err
		}
		steps, err := tx.Steps(ctx, sessionID)
		if err != nil {
			return err
		}
		for _, item := range steps {
			if item.ID == id || (!slices.Contains(item.Blocks, id) && !slices.Contains(item.BlockedBy, id)) {
				continue
			}
			item.Blocks = slices.DeleteFunc(item.Blocks, func(n int) bool { return n == id })
			item.BlockedBy = slices.DeleteFunc(item.BlockedBy, func(n int) bool { return n == id })
			if err := tx.SaveStep(ctx, item); err != nil {
				return err
			}
		}
		_, err = tx.q.ExecContext(ctx, `DELETE FROM agent_steps WHERE session_id=$1 AND id=$2`, sessionID, id)
		return err
	})
}

// ClearCompletedSteps 在全部步骤均为 completed 时整份清空清单并标记 AspectSteps, step_seq 保持递增.
func (tx *Tx) ClearCompletedSteps(ctx context.Context, sessionID int64) error {
	res, err := tx.q.ExecContext(ctx, `
DELETE FROM agent_steps
WHERE session_id=$1 AND NOT EXISTS (
  SELECT 1 FROM agent_steps WHERE session_id=$1 AND status<>$2
)`, sessionID, session.StepCompleted)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n > 0 {
		tx.touch(sessionID, AspectSteps)
	}
	return nil
}

func nonNil(in []int) []int {
	if in == nil {
		return []int{}
	}
	return in
}
