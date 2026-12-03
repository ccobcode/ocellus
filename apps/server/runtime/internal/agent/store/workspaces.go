package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// agent_workspaces 保存工作空间级覆盖配置 (每工作空间一行, NULL 列跟随全局设置); 全部覆盖列归空时自动删除该行.

const workspaceCols = `workspace_id, dir, extra_dirs, env, mode, image, prompt`

func scanWorkspaceConfig(r Scanner) (int64, workspace.Config, error) {
	var id int64
	var dir, env, mode, image, prompt sql.Null[string]
	var extra []byte
	if err := r.Scan(&id, &dir, &extra, &env, &mode, &image, &prompt); err != nil {
		return 0, workspace.Config{}, err
	}
	c := workspace.Config{Env: Ptr(env), Environment: workspace.EnvironmentOverride{Mode: Ptr(mode), Image: Ptr(image), Prompt: Ptr(prompt)}}
	if dir.Valid {
		var more []string
		if err := json.Unmarshal(extra, &more); err != nil {
			return 0, workspace.Config{}, err
		}
		c.Dirs = append([]string{dir.V}, more...)
	}
	return id, c, nil
}

// WorkspaceConfigs 返回全部存在覆盖配置的工作空间映射 (workspace_id -> Config).
func (s *Store) WorkspaceConfigs(ctx context.Context) (map[int64]workspace.Config, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+workspaceCols+` FROM agent_workspaces`)
	type row struct {
		id int64
		c  workspace.Config
	}
	list, err := Collect(nil, rows, err, func(r Scanner) (row, error) {
		id, c, err := scanWorkspaceConfig(r)
		return row{id, c}, err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int64]workspace.Config, len(list))
	for _, x := range list {
		out[x.id] = x.c
	}
	return out, nil
}

// WorkspaceConfig 读取单个工作空间覆盖配置; ok 为 false 表示全部跟随全局设置.
func (s *Store) WorkspaceConfig(ctx context.Context, workspaceID int64) (c workspace.Config, ok bool, err error) {
	_, c, err = scanWorkspaceConfig(s.q.QueryRowContext(ctx, `SELECT `+workspaceCols+` FROM agent_workspaces WHERE workspace_id=$1`, workspaceID))
	if errors.Is(err, sql.ErrNoRows) {
		return workspace.Config{}, false, nil
	}
	return c, err == nil, err
}

// SaveWorkspaceDirs 保存工作空间工作目录列表 (dir 为默认目录, extra 依次附加).
func (s *Store) SaveWorkspaceDirs(ctx context.Context, workspaceID int64, dir string, extra ...string) error {
	if extra == nil {
		extra = []string{}
	}
	encoded, err := json.Marshal(extra)
	if err != nil {
		return err
	}
	_, err = s.q.ExecContext(ctx, `INSERT INTO agent_workspaces (workspace_id, dir, extra_dirs) VALUES ($1, $2, $3)
ON CONFLICT (workspace_id) DO UPDATE SET dir = EXCLUDED.dir, extra_dirs = EXCLUDED.extra_dirs, updated_at = now()`, workspaceID, dir, string(encoded))
	return err
}

// SaveWorkspaceEnv 保存或清除 (nil) 工作空间沙箱环境变量覆盖.
func (s *Store) SaveWorkspaceEnv(ctx context.Context, workspaceID int64, env *string) error {
	return s.saveWorkspace(ctx, workspaceID, `env = EXCLUDED.env`, `INSERT INTO agent_workspaces (workspace_id, env) VALUES ($1, $2)`, env)
}

// SaveWorkspaceEnvironment 保存工作空间执行环境覆盖 (nil 项回退至全局设置).
func (s *Store) SaveWorkspaceEnvironment(ctx context.Context, workspaceID int64, ov workspace.EnvironmentOverride) error {
	return s.saveWorkspace(ctx, workspaceID, `mode = EXCLUDED.mode, image = EXCLUDED.image, prompt = EXCLUDED.prompt`,
		`INSERT INTO agent_workspaces (workspace_id, mode, image, prompt) VALUES ($1, $2, $3, $4)`, ov.Mode, ov.Image, ov.Prompt)
}

func (s *Store) saveWorkspace(ctx context.Context, workspaceID int64, set, insert string, args ...any) error {
	return s.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.q.ExecContext(ctx, insert+` ON CONFLICT (workspace_id) DO UPDATE SET `+set+`, updated_at = now()`, append([]any{workspaceID}, args...)...); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(ctx, `DELETE FROM agent_workspaces
WHERE workspace_id = $1 AND dir IS NULL AND env IS NULL AND mode IS NULL AND image IS NULL AND prompt IS NULL`, workspaceID)
		return err
	})
}

// DeleteWorkspaceConfig 删除工作空间配置记录 (保留磁盘目录).
func (s *Store) DeleteWorkspaceConfig(ctx context.Context, workspaceID int64) error {
	_, err := s.q.ExecContext(ctx, `DELETE FROM agent_workspaces WHERE workspace_id=$1`, workspaceID)
	return err
}
