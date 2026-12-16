package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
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

// DeleteProvider 删除供应商; 会话与设置只存模型引用, 删除后由 ModelByRef/DefaultModel 动态解析.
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

// ModelRef 返回模型引用 "<供应商 id>:<模型 id>"; 同一模型 id 可配置在多个供应商下 (如同一模型的多个账号), 引用须带上供应商.
// providerID 不大于 0 时返回裸模型 id.
func ModelRef(providerID int64, modelID string) string {
	if providerID <= 0 {
		return modelID
	}
	return strconv.FormatInt(providerID, 10) + ":" + modelID
}

// splitModelRef 在首个冒号处拆分模型引用; 前缀不是正整数时整串为裸模型 id (模型 id 自身可含冒号).
func splitModelRef(ref string) (providerID int64, modelID string) {
	head, tail, ok := strings.Cut(ref, ":")
	if !ok {
		return 0, ref
	}
	id, err := strconv.ParseInt(head, 10, 64)
	if err != nil || id <= 0 {
		return 0, ref
	}
	return id, tail
}

// ModelByRef 解析模型引用: 限定引用取该供应商下的该模型; 裸模型 id (Role 声明与插件清单),
// 以及供应商已删除或不再列出该模型的限定引用, 按模型 id 取首个列出它的供应商.
func (s *Store) ModelByRef(ctx context.Context, ref string) (*LLMProvider, *LLMModel, error) {
	all, err := s.Providers(ctx)
	if err != nil {
		return nil, nil, err
	}
	providerID, modelID := splitModelRef(ref)
	var fbP *LLMProvider
	var fbM *LLMModel
	for _, p := range all {
		for i := range p.Models {
			if p.Models[i].ID != modelID {
				continue
			}
			if p.ID == providerID {
				return p, &p.Models[i], nil
			}
			if fbP == nil {
				fbP, fbM = p, &p.Models[i]
			}
		}
	}
	if fbP != nil {
		return fbP, fbM, nil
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
