package store

import "context"

// agent_settings 为单行配置表 (CHECK (id = 1), id 无默认值), 写入须显式指定 id=1.

// Settings 读取运行设置 JSON; 记录缺失时先写入默认值 def.
func (s *Store) Settings(ctx context.Context, def []byte) ([]byte, error) {
	if _, err := s.q.ExecContext(ctx, `INSERT INTO agent_settings (id, value) VALUES (1, $1) ON CONFLICT (id) DO NOTHING`, def); err != nil {
		return nil, err
	}
	var raw []byte
	err := s.q.QueryRowContext(ctx, `SELECT value FROM agent_settings`).Scan(&raw)
	return raw, err
}

func (s *Store) SaveSettings(ctx context.Context, value []byte) error {
	_, err := s.q.ExecContext(ctx, `
INSERT INTO agent_settings (id, value) VALUES (1, $1)
ON CONFLICT (id) DO UPDATE SET value = excluded.value, updated_at = now()`, value)
	return err
}
