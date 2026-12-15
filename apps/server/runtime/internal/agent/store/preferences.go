package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
)

// Preferences 读取单行个人偏好 (agent_preferences, id=1), 记录缺失时返回零值.
func (s *Store) Preferences(ctx context.Context) (config.Preferences, error) {
	var p config.Preferences
	err := s.q.QueryRowContext(ctx, `SELECT reply_language, model, thinking, effort FROM agent_preferences WHERE id = 1`).
		Scan(&p.ReplyLanguage, &p.Model, &p.Thinking, &p.Effort)
	if errors.Is(err, sql.ErrNoRows) {
		return config.Preferences{}, nil
	}
	return p, err
}

func (s *Store) SetReplyLanguage(ctx context.Context, lang string) error {
	_, err := s.q.ExecContext(ctx, `
INSERT INTO agent_preferences (id, reply_language) VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET reply_language = excluded.reply_language, updated_at = now()`, lang)
	return err
}

// RememberChoice 仅更新非 nil 字段.
func (s *Store) RememberChoice(ctx context.Context, c config.ChoicePatch) error {
	_, err := s.q.ExecContext(ctx, `
INSERT INTO agent_preferences (id, model, thinking, effort) VALUES (1, coalesce($1, ''), coalesce($2, ''), coalesce($3, ''))
ON CONFLICT (id) DO UPDATE SET
  model = coalesce($1, agent_preferences.model),
  thinking = coalesce($2, agent_preferences.thinking),
  effort = coalesce($3, agent_preferences.effort),
  updated_at = now()`, c.Model, c.Thinking, c.Effort)
	return err
}
