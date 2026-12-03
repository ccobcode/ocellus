package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// ErrMCPServerExists 表示 MCP 服务器重名 (名称作为工具前缀 mcp__<name>__<tool> 须唯一).
var ErrMCPServerExists = errors.New("an MCP server with this name already exists")

// MCPServer 为外部 MCP 服务器配置; EnvEnc 与 HeadersEnc 仅存密文且不经 JSON 序列化输出.
type MCPServer struct {
	ID         int64     `json:"id"`
	Name       string    `json:"name"`
	Transport  string    `json:"transport"` // stdio | http | sse
	Command    string    `json:"command"`
	Args       []string  `json:"args"`
	EnvEnc     string    `json:"-"`
	URL        string    `json:"url"`
	HeadersEnc string    `json:"-"`
	TimeoutSec int       `json:"timeout"`
	Enabled    bool      `json:"enabled"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

const mcpServerCols = `id, name, transport, command, args, env_enc, url, headers_enc, timeout_sec, enabled, created_at, updated_at`

func scanMCPServer(r Scanner) (*MCPServer, error) {
	var s MCPServer
	var args []byte
	if err := r.Scan(&s.ID, &s.Name, &s.Transport, &s.Command, &args, &s.EnvEnc, &s.URL, &s.HeadersEnc, &s.TimeoutSec, &s.Enabled, &s.CreatedAt, &s.UpdatedAt); err != nil {
		return nil, NotFound(err)
	}
	if err := json.Unmarshal(args, &s.Args); err != nil {
		return nil, fmt.Errorf("decode mcp server args: %w", err)
	}
	return &s, nil
}

func (s *Store) MCPServers(ctx context.Context) ([]*MCPServer, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+mcpServerCols+` FROM agent_mcp_servers ORDER BY name`)
	return Collect(nil, rows, err, scanMCPServer)
}

func (s *Store) MCPServer(ctx context.Context, id int64) (*MCPServer, error) {
	return scanMCPServer(s.q.QueryRowContext(ctx, `SELECT `+mcpServerCols+` FROM agent_mcp_servers WHERE id=$1`, id))
}

// SaveMCPServer 新增 (ID==0) 或更新 MCP 服务器; 更新时 setEnv/setHeaders 为 false 的密文列保留现有值.
func (s *Store) SaveMCPServer(ctx context.Context, v *MCPServer, setEnv, setHeaders bool) (*MCPServer, error) {
	if v.Args == nil {
		v.Args = []string{}
	}
	args, err := json.Marshal(v.Args)
	if err != nil {
		return nil, err
	}
	var row Scanner
	if v.ID == 0 {
		row = s.q.QueryRowContext(ctx, `
INSERT INTO agent_mcp_servers (name, transport, command, args, env_enc, url, headers_enc, timeout_sec, enabled)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING `+mcpServerCols,
			v.Name, v.Transport, v.Command, args, v.EnvEnc, v.URL, v.HeadersEnc, v.TimeoutSec, v.Enabled)
	} else {
		row = s.q.QueryRowContext(ctx, `
UPDATE agent_mcp_servers SET name=$2, transport=$3, command=$4, args=$5, url=$6, timeout_sec=$7, enabled=$8,
    env_enc=CASE WHEN $9 THEN $10 ELSE env_enc END,
    headers_enc=CASE WHEN $11 THEN $12 ELSE headers_enc END,
    updated_at=now()
WHERE id=$1 RETURNING `+mcpServerCols,
			v.ID, v.Name, v.Transport, v.Command, args, v.URL, v.TimeoutSec, v.Enabled, setEnv, v.EnvEnc, setHeaders, v.HeadersEnc)
	}
	saved, err := scanMCPServer(row)
	if sqldb.IsUnique(err) {
		return nil, ErrMCPServerExists
	}
	return saved, err
}

func (s *Store) DeleteMCPServer(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM agent_mcp_servers WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
