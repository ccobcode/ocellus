package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Bug 报告分类: behavior 为模型行为问题, product 为工具或运行时缺陷.
const (
	BugBehavior = "behavior"
	BugProduct  = "product"
)

const (
	ReporterModel = "model"
	ReporterUser  = "user"
)

const (
	MaxBugTitleChars = 200
	MaxBugFieldChars = 4000
)

var ErrBugReportInvalid = errors.New("invalid bug report")

type BugReport struct {
	ID            int64  `json:"id"`
	SessionID     int64  `json:"session_id"`
	RootSessionID int64  `json:"root_session_id"`
	WorkspaceID   int64  `json:"workspace_id"`
	Role          string `json:"role"`
	Model         string `json:"model"`
	// Reporter 默认为 ReporterModel.
	Reporter     string     `json:"reporter"`
	Category     string     `json:"category"`
	Title        string     `json:"title"`
	WhatHappened string     `json:"what_happened"`
	UserSaid     string     `json:"user_said"`
	Repro        string     `json:"repro"`
	Evidence     string     `json:"evidence"`
	Cause        string     `json:"cause"`
	CreatedAt    time.Time  `json:"created_at"`
	ArchivedAt   *time.Time `json:"archived_at"`
}

const bugReportCols = `id, session_id, root_session_id, workspace_id, role, model, reporter, category, title, what_happened, user_said, repro, evidence, cause, created_at, archived_at`

func scanBugReport(r Scanner) (BugReport, error) {
	var b BugReport
	err := r.Scan(&b.ID, &b.SessionID, &b.RootSessionID, &b.WorkspaceID, &b.Role, &b.Model, &b.Reporter, &b.Category, &b.Title, &b.WhatHappened,
		&b.UserSaid, &b.Repro, &b.Evidence, &b.Cause, &b.CreatedAt, &b.ArchivedAt)
	return b, err
}

// CreateBugReport 按 (session_id, title) 幂等记录报告 (冲突时返回已有记录且 created 为 false); ReporterModel 额外要求 user_said 与 repro 非空.
func (s *Store) CreateBugReport(ctx context.Context, b BugReport) (*BugReport, bool, error) {
	if b.Reporter == "" {
		b.Reporter = ReporterModel
	}
	if !slices.Contains([]string{ReporterModel, ReporterUser}, b.Reporter) {
		return nil, false, fmt.Errorf("%w: reporter is %s or %s", ErrBugReportInvalid, ReporterModel, ReporterUser)
	}
	if !slices.Contains([]string{BugBehavior, BugProduct}, b.Category) {
		return nil, false, fmt.Errorf("%w: category is %s or %s", ErrBugReportInvalid, BugBehavior, BugProduct)
	}
	byModel := b.Reporter == ReporterModel
	fields := []struct {
		name     string
		v        *string
		required bool
		max      int
	}{
		{"title", &b.Title, true, MaxBugTitleChars},
		{"what_happened", &b.WhatHappened, true, MaxBugFieldChars},
		{"user_said", &b.UserSaid, byModel, MaxBugFieldChars},
		{"repro", &b.Repro, byModel, MaxBugFieldChars},
		{"evidence", &b.Evidence, false, MaxBugFieldChars},
		{"cause", &b.Cause, false, MaxBugFieldChars},
	}
	for _, f := range fields {
		*f.v = strings.TrimSpace(*f.v)
		if f.required && *f.v == "" {
			return nil, false, fmt.Errorf("%w: %s is empty", ErrBugReportInvalid, f.name)
		}
		if n := len([]rune(*f.v)); n > f.max {
			return nil, false, fmt.Errorf("%w: %s has %d characters, over the limit of %d", ErrBugReportInvalid, f.name, n, f.max)
		}
	}
	created, err := scanBugReport(s.q.QueryRowContext(ctx, `
INSERT INTO agent_bug_reports (session_id, root_session_id, workspace_id, role, model, reporter, category, title, what_happened, user_said, repro, evidence, cause)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
ON CONFLICT (session_id, title) DO NOTHING
RETURNING `+bugReportCols,
		b.SessionID, b.RootSessionID, b.WorkspaceID, b.Role, b.Model, b.Reporter, b.Category, b.Title, b.WhatHappened, b.UserSaid, b.Repro, b.Evidence, b.Cause))
	if err == nil {
		return &created, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, false, err
	}
	existing, err := scanBugReport(s.q.QueryRowContext(ctx, `SELECT `+bugReportCols+` FROM agent_bug_reports WHERE session_id = $1 AND title = $2`,
		b.SessionID, b.Title))
	if err != nil {
		return nil, false, err
	}
	return &existing, false, nil
}

// BugReportQuery 定义报告分页查询 (默认 Limit 200, 上限 MaxListLimit).
type BugReportQuery struct {
	Archived bool
	Limit    int
	Offset   int
}

func (s *Store) BugReports(ctx context.Context, q BugReportQuery) ([]BugReport, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.q.QueryContext(ctx, `SELECT `+bugReportCols+` FROM agent_bug_reports WHERE (archived_at IS NOT NULL) = $1
ORDER BY id DESC LIMIT $2 OFFSET $3`, q.Archived, min(limit, MaxListLimit), max(q.Offset, 0))
	return Collect([]BugReport{}, rows, err, scanBugReport)
}

func (s *Store) CountBugReports(ctx context.Context) (open, archived int, err error) {
	err = s.q.QueryRowContext(ctx, `SELECT count(*) FILTER (WHERE archived_at IS NULL), count(*) FILTER (WHERE archived_at IS NOT NULL)
FROM agent_bug_reports`).Scan(&open, &archived)
	return open, archived, err
}

// SetBugReportArchived 设置或清除 archived_at (已归档时保留已有时间戳); 不存在返回 ErrNotFound.
func (s *Store) SetBugReportArchived(ctx context.Context, id int64, archived bool) error {
	res, err := s.q.ExecContext(ctx, `UPDATE agent_bug_reports SET archived_at = CASE WHEN $2 THEN COALESCE(archived_at, now()) ELSE NULL END, updated_at = now() WHERE id = $1`, id, archived)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteBugReport(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM agent_bug_reports WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
