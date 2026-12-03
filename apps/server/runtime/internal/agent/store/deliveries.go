package store

import (
	"context"
	"database/sql"
	"errors"
)

// 运行时事件 (子会话完成, 后台 shell 结束, Monitor 输出) 由各领域落库并递增会话 event_seq,
// 在调模型前 (见 harness.PreModelCall) 按序号拉取并在同事务写入历史与推进 event_ack.

// RingSession 递增会话 event_seq 并置会话为排队运行态 (调用方须先在写事务内确认会话可接收新事件), 返回事件送达序号.
func (tx *Tx) RingSession(ctx context.Context, id int64) (int64, error) {
	var seq int64
	if err := tx.q.QueryRowContext(ctx, `UPDATE agent_sessions SET event_seq = event_seq + 1 WHERE id=$1 RETURNING event_seq`, id).Scan(&seq); err != nil {
		return 0, NotFound(err)
	}
	return seq, tx.markQueued(ctx, id)
}

// EventSeq 读取当前 event_seq, 消费前快照并于消费后传给 AckEvents.
func (s *Store) EventSeq(ctx context.Context, id int64) (int64, error) {
	var n int64
	err := s.q.QueryRowContext(ctx, `SELECT event_seq FROM agent_sessions WHERE id=$1`, id).Scan(&n)
	return n, NotFound(err)
}

// AckEvents 单调推进会话的 event_ack 至至少 seq.
func (s *Store) AckEvents(ctx context.Context, id, seq int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET event_ack = GREATEST(event_ack, $2) WHERE id=$1`, id, seq)
	return err
}

// DiscardEvents 在 stop 时将 event_ack 对齐至 event_seq (各领域另行清理自身待送达记录).
func (s *Store) DiscardEvents(ctx context.Context, id int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET event_ack = event_seq WHERE id=$1`, id)
	return err
}

// Owed 表示领域尚未送达的运行时事件 (实体 id, 文本与送达序号).
type Owed struct {
	ID   int64
	Text string
	Seq  int64
}

func (s *Store) owed(ctx context.Context, query string, args ...any) ([]Owed, error) {
	rows, err := s.q.QueryContext(ctx, query, args...)
	return Collect(nil, rows, err, func(r Scanner) (Owed, error) {
		var o Owed
		err := r.Scan(&o.ID, &o.Text, &o.Seq)
		return o, err
	})
}

func (s *Store) affected(ctx context.Context, query string, args ...any) (bool, error) {
	res, err := s.q.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// TakeAwaited 清除子会话的 awaited 标记 (由父会话入队时置位) 并返回清除前状态.
func (s *Store) TakeAwaited(ctx context.Context, childID int64) (bool, error) {
	return s.affected(ctx, `UPDATE agent_sessions SET awaited=false WHERE id=$1 AND awaited`, childID)
}

// OweChildNotification 在子会话行写入待送达给父会话的通知 (覆盖尚未送达的同子会话通知) 与送达序号 seq.
func (s *Store) OweChildNotification(ctx context.Context, childID int64, text string, seq int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET notification=$2, notification_seq=$3 WHERE id=$1`, childID, text, seq)
	return err
}

func (s *Store) ChildNotifications(ctx context.Context, parentSessionID int64) ([]Owed, error) {
	return s.owed(ctx, `SELECT id, notification, notification_seq FROM agent_sessions WHERE parent_session_id=$1 AND notification IS NOT NULL ORDER BY notification_seq, id`, parentSessionID)
}

// AckChildNotification 仅在当前待送达通知与 text 一致时标记已送达, 返回是否命中.
func (s *Store) AckChildNotification(ctx context.Context, childID int64, text string) (bool, error) {
	return s.affected(ctx, `UPDATE agent_sessions SET notification=NULL, notification_seq=NULL WHERE id=$1 AND notification=$2`, childID, text)
}

// ClearChildNotifications 清除已作为等待结果直接并入父会话工具结果的子会话通知.
func (s *Store) ClearChildNotifications(ctx context.Context, parentSessionID int64, childIDs []int64) error {
	if len(childIDs) == 0 {
		return nil
	}
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET notification=NULL, notification_seq=NULL WHERE parent_session_id=$1 AND id = ANY($2) AND notification IS NOT NULL`, parentSessionID, childIDs)
	return err
}

func (s *Store) DiscardChildNotifications(ctx context.Context, parentSessionID int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_sessions SET notification=NULL, notification_seq=NULL WHERE parent_session_id=$1 AND notification IS NOT NULL`, parentSessionID)
	return err
}

func (s *Store) OweShellNotification(ctx context.Context, shellID int64, text string, seq int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_shells SET notification=$2, notification_seq=$3 WHERE id=$1`, shellID, text, seq)
	return err
}

func (s *Store) ShellNotifications(ctx context.Context, sessionID int64) ([]Owed, error) {
	return s.owed(ctx, `SELECT id, notification, notification_seq FROM agent_shells WHERE session_id=$1 AND notification IS NOT NULL ORDER BY notification_seq, id`, sessionID)
}

// AckShellNotification 仅在当前通知与 text 一致时标记已送达, 返回是否命中.
func (s *Store) AckShellNotification(ctx context.Context, shellID int64, text string) (bool, error) {
	return s.affected(ctx, `UPDATE agent_shells SET notification=NULL, notification_seq=NULL WHERE id=$1 AND notification=$2`, shellID, text)
}

// DiscardShellNotifications 在 stop 时清空会话后台 shell 的待送达通知与 Monitor 唤醒序号.
func (s *Store) DiscardShellNotifications(ctx context.Context, sessionID int64) error {
	_, err := s.q.ExecContext(ctx, `UPDATE agent_shells SET notification=NULL, notification_seq=NULL, monitor_seq=NULL WHERE session_id=$1 AND (notification IS NOT NULL OR monitor_seq IS NOT NULL)`, sessionID)
	return err
}

// MonitorCursor 记录 Monitor 后台 shell 的送达进度 (已送达字节偏移, 事件计数与待消费序号).
type MonitorCursor struct {
	ShellID   int64
	Delivered int64
	Events    int
	Seq       int64
}

// Monitor 进度由三列维护: observed (已知可送达字节上限), delivered (已送达偏移) 与 monitor_seq (待消费唤醒序号).
// 当 observed > delivered 且未达事件上限时保持挂起唤醒; 进程重启由 harness.recoverShells 按输出文件末尾补记 observed.

// ObserveMonitor 单调推进 observed 至 upto; 若存在未送达数据, 尚未挂起唤醒且未达 limit, 则唤醒会话并写入 monitor_seq.
func (tx *Tx) ObserveMonitor(ctx context.Context, shellID, sessionID, upto int64, limit int) (bool, error) {
	var owed bool
	if err := tx.q.QueryRowContext(ctx, `UPDATE agent_shells SET observed=GREATEST(observed, $2) WHERE id=$1 AND monitor
RETURNING observed > delivered AND monitor_seq IS NULL AND events < $3`, shellID, upto, limit).Scan(&owed); err != nil || !owed {
		return false, NotFound(err)
	}
	return true, tx.ringMonitor(ctx, shellID, sessionID)
}

func (tx *Tx) ringMonitor(ctx context.Context, shellID, sessionID int64) error {
	seq, err := tx.RingSession(ctx, sessionID)
	if err != nil {
		return err
	}
	_, err = tx.q.ExecContext(ctx, `UPDATE agent_shells SET monitor_seq=$2 WHERE id=$1`, shellID, seq)
	return err
}

func (s *Store) MonitorCursors(ctx context.Context, sessionID int64) ([]MonitorCursor, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT id, delivered, events, monitor_seq FROM agent_shells
WHERE session_id=$1 AND monitor AND monitor_seq IS NOT NULL ORDER BY monitor_seq, id`, sessionID)
	return Collect(nil, rows, err, func(r Scanner) (MonitorCursor, error) {
		var c MonitorCursor
		err := r.Scan(&c.ShellID, &c.Delivered, &c.Events, &c.Seq)
		return c, err
	})
}

// AdvanceMonitor 以 CAS 方式将 delivered 从 from 推进至 to 并清除 monitor_seq (不匹配时返回 false).
// 若 again 为 true 且仍有未送达字节 (observed > to) 且未达 limit, 在同事务内再次唤醒会话.
func (s *Store) AdvanceMonitor(ctx context.Context, shellID, from, to int64, events int, again bool, limit int) (bool, error) {
	advanced := false
	err := s.InTx(ctx, func(tx *Tx) error {
		var sessionID, observed int64
		var n int
		err := tx.q.QueryRowContext(ctx, `UPDATE agent_shells SET delivered=$3, events=events+$4, monitor_seq=NULL
WHERE id=$1 AND delivered=$2 AND monitor_seq IS NOT NULL RETURNING session_id, observed, events`, shellID, from, to, events).Scan(&sessionID, &observed, &n)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		advanced = true
		if !again || observed <= to || n >= limit {
			return nil
		}
		return tx.ringMonitor(ctx, shellID, sessionID)
	})
	return advanced, err
}
