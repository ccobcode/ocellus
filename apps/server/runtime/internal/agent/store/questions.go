package store

import (
	"context"
	"encoding/json"
	"errors"
	"maps"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
)

const questionCols = `id, workspace_id, session_id, tool_use_id, questions, status, answers, answered_by, created_at, answered_at`

func scanQuestion(row Scanner) (*question.Request, error) {
	var q question.Request
	var questions, answers []byte
	if err := row.Scan(&q.ID, &q.WorkspaceID, &q.SessionID, &q.ToolUseID, &questions, &q.Status, &answers, &q.AnsweredBy, &q.CreatedAt, &q.AnsweredAt); err != nil {
		return nil, NotFound(err)
	}
	if err := json.Unmarshal(questions, &q.Questions); err != nil {
		return nil, err
	}
	if len(answers) > 0 {
		if err := json.Unmarshal(answers, &q.Answers); err != nil {
			return nil, err
		}
	}
	return &q, nil
}

func (s *Store) CreateUserQuestion(ctx context.Context, sessionID int64, callID string, in question.Input) (*question.Request, error) {
	if err := in.Validate(); err != nil {
		return nil, err
	}
	if callID == "" {
		return nil, question.ErrInvalid
	}
	raw, err := json.Marshal(in.Questions)
	if err != nil {
		return nil, err
	}
	var out *question.Request
	err = s.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.Session(ctx, sessionID); err != nil {
			return err
		}
		ss, err := tx.Session(ctx, sessionID)
		if err != nil {
			return err
		}
		if ss.Stopping() || !ss.InRound() || ss.ReadOnlyReason != "" {
			return ErrStopping
		}
		out, err = scanQuestion(tx.q.QueryRowContext(ctx, `INSERT INTO agent_user_questions(workspace_id,session_id,tool_use_id,questions)
VALUES ($1,$2,$3,$4) ON CONFLICT(session_id,tool_use_id) DO UPDATE SET tool_use_id=EXCLUDED.tool_use_id RETURNING `+questionCols, ss.WorkspaceID, sessionID, callID, string(raw)))
		tx.touch(sessionID, AspectQuestions)
		return err
	})
	return out, err
}

func (s *Store) UserQuestion(ctx context.Context, id int64) (*question.Request, error) {
	return scanQuestion(s.q.QueryRowContext(ctx, `SELECT `+questionCols+` FROM agent_user_questions WHERE id=$1`, id))
}

// SessionQuestions 按 id 升序列出会话提问 (status 为空时返回全部).
func (s *Store) SessionQuestions(ctx context.Context, sessionID int64, status string) ([]*question.Request, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+questionCols+` FROM agent_user_questions WHERE session_id=$1 AND ($2='' OR status=$2) ORDER BY id`, sessionID, status)
	return Collect([]*question.Request{}, rows, err, scanQuestion)
}

// AnswerUserQuestion 在写事务内记录回答 (相同回答幂等返回); 仅接受处于运行轮且非停止/只读状态的会话, 回答落库即作为持久化恢复信号.
func (s *Store) AnswerUserQuestion(ctx context.Context, id int64, answers question.Answers, by string) (*question.Request, error) {
	var out *question.Request
	err := s.InTx(ctx, func(tx *Tx) error {
		q, err := tx.UserQuestion(ctx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Session(ctx, q.SessionID); err != nil {
			return err
		}
		q, err = scanQuestion(tx.q.QueryRowContext(ctx, `SELECT `+questionCols+` FROM agent_user_questions WHERE id=$1`, id))
		if err != nil {
			return err
		}
		if q.Status == question.StatusAnswered && maps.Equal(q.Answers, answers) {
			out = q
			return nil
		}
		if q.Status != question.StatusOpen {
			return question.ErrConflict
		}
		ss, err := tx.Session(ctx, q.SessionID)
		if err != nil {
			return err
		}
		if ss.Stopping() || !ss.InRound() || ss.ReadOnlyReason != "" {
			return question.ErrConflict
		}
		if err := q.ValidateAnswers(answers); err != nil {
			return err
		}
		raw, err := json.Marshal(answers)
		if err != nil {
			return err
		}
		out, err = scanQuestion(tx.q.QueryRowContext(ctx, `UPDATE agent_user_questions SET status=$2,answers=$3,answered_by=$4,answered_at=now(),updated_at=now() WHERE id=$1 RETURNING `+questionCols,
			id, question.StatusAnswered, string(raw), by))
		tx.touch(q.SessionID, AspectQuestions)
		return err
	})
	return out, err
}

func (s *Store) CancelUserQuestions(ctx context.Context, sessionID int64) error {
	_, err := s.touchReturned(ctx, AspectQuestions, `UPDATE agent_user_questions SET status=$2, updated_at=now() WHERE session_id=$1 AND status=$3 RETURNING session_id`,
		sessionID, question.StatusCancelled, question.StatusOpen)
	return err
}

// UserQuestionResult 生成已回答或已作废提问的工具结果 (output, isError, done); 未回答时 done 为 false.
func (s *Store) UserQuestionResult(ctx context.Context, id, sessionID int64) (string, bool, bool, error) {
	q, err := s.UserQuestion(ctx, id)
	if err != nil {
		return "", false, false, err
	}
	if q.SessionID != sessionID {
		return "", false, false, errors.New("question belongs to another session")
	}
	if q.Status == question.StatusOpen {
		return "", false, false, nil
	}
	if q.Status == question.StatusCancelled {
		return "The user question was cancelled.", true, true, nil
	}
	raw, err := json.Marshal(struct {
		Questions []question.Question `json:"questions"`
		Answers   question.Answers    `json:"answers"`
	}{q.Questions, q.Answers})
	return string(raw), false, true, err
}
