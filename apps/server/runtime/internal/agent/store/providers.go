package store

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// LLMModel 定义供应商模型及其画像参数; 零值或 nil 项按协议默认值补全 (见 modelport).
type LLMModel struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	IsDefault     bool   `json:"is_default,omitempty"`
	ContextWindow int    `json:"context_window,omitempty"`
	MaxTokens     int    `json:"max_tokens,omitempty"`
	Images        *bool  `json:"images,omitempty"`
	PDF           *bool  `json:"pdf,omitempty"`
	// ThinkingOn/ThinkingOff 为开启或关闭思考时发送的 thinking 类型 (见 loop.Profile).
	ThinkingOn  *string `json:"thinking_on,omitempty"`
	ThinkingOff *string `json:"thinking_off,omitempty"`
}

// LLMProvider 为模型供应商配置; APIKeyEnc 仅存密文且不经 JSON 序列化输出.
type LLMProvider struct {
	ID        int64      `json:"id"`
	Name      string     `json:"name"`
	Kind      string     `json:"kind"` // anthropic | openai
	BaseURL   string     `json:"base_url"`
	APIKeyEnc string     `json:"-"`
	Models    []LLMModel `json:"models"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

const providerCols = `id, name, kind, COALESCE(base_url, ''), COALESCE(api_key_enc, ''), models, created_at, updated_at`

func scanProvider(r interface{ Scan(...any) error }) (*LLMProvider, error) {
	var p LLMProvider
	var raw []byte
	if err := r.Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.APIKeyEnc, &raw, &p.CreatedAt, &p.UpdatedAt); err != nil {
		return nil, NotFound(err)
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &p.Models); err != nil {
			return nil, fmt.Errorf("decode provider models: %w", err)
		}
	}
	return &p, nil
}

func (s *Store) Providers(ctx context.Context) ([]*LLMProvider, error) {
	rows, err := s.q.QueryContext(ctx, `SELECT `+providerCols+` FROM agent_providers ORDER BY id`)
	return Collect(nil, rows, err, scanProvider)
}

func (s *Store) Provider(ctx context.Context, id int64) (*LLMProvider, error) {
	return scanProvider(s.q.QueryRowContext(ctx, `SELECT `+providerCols+` FROM agent_providers WHERE id=$1`, id))
}

// SaveProvider 在事务内新增 (ID==0) 或更新供应商并保持全局至多一个默认模型; setKey 为 false 时保留现有 APIKeyEnc.
func (s *Store) SaveProvider(ctx context.Context, p *LLMProvider, setKey bool) (*LLMProvider, error) {
	models, err := json.Marshal(p.Models)
	if err != nil {
		return nil, err
	}
	var id int64
	err = s.InTx(ctx, func(tx *Tx) error {
		if hasDefault(p.Models) {
			all, err := tx.Providers(ctx)
			if err != nil {
				return err
			}
			for _, other := range all {
				if other.ID == p.ID || !hasDefault(other.Models) {
					continue
				}
				for i := range other.Models {
					other.Models[i].IsDefault = false
				}
				raw, _ := json.Marshal(other.Models)
				if _, err := tx.q.ExecContext(ctx, `UPDATE agent_providers SET models=$2, updated_at=now() WHERE id=$1`, other.ID, raw); err != nil {
					return err
				}
			}
		}
		if p.ID == 0 {
			return tx.q.QueryRowContext(ctx, `
INSERT INTO agent_providers (name, kind, base_url, api_key_enc, models)
VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),$5) RETURNING id`,
				p.Name, p.Kind, p.BaseURL, p.APIKeyEnc, models).Scan(&id)
		}
		id = p.ID
		query := `UPDATE agent_providers SET name=$2, kind=$3, base_url=NULLIF($4,''), models=$5, updated_at=now()`
		args := []any{p.ID, p.Name, p.Kind, p.BaseURL, models}
		if setKey {
			query += `, api_key_enc=NULLIF($6,'')`
			args = append(args, p.APIKeyEnc)
		}
		res, err := tx.q.ExecContext(ctx, query+` WHERE id=$1`, args...)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Provider(ctx, id)
}

func hasDefault(models []LLMModel) bool {
	for _, m := range models {
		if m.IsDefault {
			return true
		}
	}
	return false
}

// DeleteProvider 删除供应商; 会话与设置仅按模型 id 关联, 删除后通过 ModelByID/DefaultModel 动态解析.
func (s *Store) DeleteProvider(ctx context.Context, id int64) error {
	res, err := s.q.ExecContext(ctx, `DELETE FROM agent_providers WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) ModelByID(ctx context.Context, id string) (*LLMProvider, *LLMModel, error) {
	all, err := s.Providers(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range all {
		for i := range p.Models {
			if p.Models[i].ID == id {
				return p, &p.Models[i], nil
			}
		}
	}
	return nil, nil, ErrNotFound
}

// DefaultModel 返回默认模型; 未显式标记默认时回退至首个含模型的供应商首项.
func (s *Store) DefaultModel(ctx context.Context) (*LLMProvider, *LLMModel, error) {
	all, err := s.Providers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var fbP *LLMProvider
	var fbM *LLMModel
	for _, p := range all {
		if len(p.Models) == 0 {
			continue
		}
		if fbP == nil {
			fbP, fbM = p, &p.Models[0]
		}
		for i := range p.Models {
			if p.Models[i].IsDefault {
				return p, &p.Models[i], nil
			}
		}
	}
	if fbP != nil {
		return fbP, fbM, nil
	}
	return nil, nil, ErrNotFound
}
