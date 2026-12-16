// Package modelport 实现 harness 的模型端口, 衔接供应商存储, secret 加解密与 llm 适配层.
package modelport

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/ccobcode/ocellus/runtime/internal/agent/llm"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/secret"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type (
	Provider    = store.LLMProvider
	Model       = store.LLMModel
	RemoteModel = llm.RemoteModel
)

// Ref 返回会话, 偏好与 Role 覆盖所存的模型引用 (见 store.ModelRef).
func Ref(providerID int64, modelID string) string { return store.ModelRef(providerID, modelID) }

func (p *Port) Providers(ctx context.Context) ([]*Provider, error) { return p.Store.Providers(ctx) }

func (p *Port) GetProvider(ctx context.Context, id int64) (*Provider, error) {
	return p.Store.Provider(ctx, id)
}

// SaveProvider 新增或更新供应商; apiKey 为 nil 保留已存密文, 空串清空, 其余在本包内加密后落库.
func (p *Port) SaveProvider(ctx context.Context, v *Provider, apiKey *string) (*Provider, error) {
	if apiKey != nil {
		v.APIKeyEnc = ""
		if *apiKey != "" {
			enc, err := secret.Encrypt(p.Key, *apiKey)
			if err != nil {
				return nil, err
			}
			v.APIKeyEnc = enc
		}
	}
	return p.Store.SaveProvider(ctx, v, apiKey != nil)
}

// UpstreamError 包装模型供应商侧的远端调用错误, 供入口层区分上游与本地故障.
type UpstreamError struct{ Err error }

func (e *UpstreamError) Error() string { return e.Err.Error() }
func (e *UpstreamError) Unwrap() error { return e.Err }

// ProbeModels 查询供应商可用模型; apiKey 为空且 providerID > 0 时解密已存密钥,
// 并只发往该供应商已存的 kind 与 base_url (请求方地址不参与), 上游失败返回 *UpstreamError.
func (p *Port) ProbeModels(ctx context.Context, kind, baseURL, apiKey string, providerID int64) ([]RemoteModel, error) {
	if apiKey == "" && providerID > 0 {
		prov, err := p.Store.Provider(ctx, providerID)
		if err != nil {
			return nil, err
		}
		if apiKey, err = secret.Decrypt(p.Key, prov.APIKeyEnc); err != nil {
			return nil, err
		}
		kind, baseURL = prov.Kind, prov.BaseURL
	}
	models, err := llm.ListModels(ctx, kind, baseURL, apiKey)
	if err != nil {
		return nil, &UpstreamError{Err: err}
	}
	return models, nil
}

func (p *Port) DeleteProvider(ctx context.Context, id int64) error {
	return p.Store.DeleteProvider(ctx, id)
}

type LLMConfig = llm.Config

// Port 实现 harness.ModelPort; mu 保护运行期可变配置 (LLM, priority) 与模型冷却表 cooling (仅存内存, 见 Fallback).
type Port struct {
	Store    *store.Store
	Key      []byte
	LLM      LLMConfig
	mu       sync.Mutex
	priority []string
	cooling  map[string]cooldown
}

func (p *Port) SetLLM(c LLMConfig) {
	p.mu.Lock()
	p.LLM = c
	p.mu.Unlock()
}

// formatDefaults 为各协议族的缺省模型画像; anthropic 默认省略 ThinkingOff (部分模型拒绝显式 disabled).
var formatDefaults = map[string]loop.Profile{
	"anthropic": {Window: 200_000, MaxOutput: 64_000, Images: true, PDF: true, ThinkingOn: "adaptive"},
	"openai":    {Window: 128_000},
}

// Resolve 解析模型引用 (见 store.ModelByRef; 空串取默认模型, 即模型优先级首项) 的画像, 供应商缺少 API Key 时报错.
// 引用的模型已不在任何供应商下时报 errModelGone, Fallback 可据此另选模型.
func (p *Port) Resolve(ctx context.Context, ref string) (loop.Profile, error) {
	prov, m, err := p.model(ctx, ref)
	if errors.Is(err, store.ErrNotFound) && ref != "" {
		return loop.Profile{}, fmt.Errorf("%w: model %s", errModelGone, ref)
	}
	if err != nil {
		return loop.Profile{}, noProvider(err)
	}
	if prov.APIKeyEnc == "" {
		return loop.Profile{}, fmt.Errorf("provider %s has no API key yet", prov.Name)
	}
	return profileOf(prov, m)
}

func (p *Port) model(ctx context.Context, ref string) (*store.LLMProvider, *store.LLMModel, error) {
	if ref != "" {
		return p.Store.ModelByRef(ctx, ref)
	}
	all, err := p.Store.Providers(ctx)
	if err != nil {
		return nil, nil, err
	}
	ordered := order(all, p.priorityList())
	if len(ordered) == 0 {
		return nil, nil, store.ErrNotFound
	}
	return ordered[0].prov, ordered[0].m, nil
}

func profileOf(prov *store.LLMProvider, m *store.LLMModel) (loop.Profile, error) {
	pr, ok := formatDefaults[prov.Kind]
	if !ok {
		return loop.Profile{}, fmt.Errorf("provider %s uses the unsupported protocol %q", prov.Name, prov.Kind)
	}
	pr.Provider, pr.Format, pr.Model = prov.ID, prov.Kind, m.ID
	if m.ContextWindow > 0 {
		pr.Window = m.ContextWindow
	}
	if m.MaxTokens > 0 {
		pr.MaxOutput = m.MaxTokens
	}
	if m.Images != nil {
		pr.Images = *m.Images
	}
	if m.PDF != nil {
		pr.PDF = *m.PDF
	}
	if m.ThinkingOn != nil {
		pr.ThinkingOn = *m.ThinkingOn
	}
	if m.ThinkingOff != nil {
		pr.ThinkingOff = *m.ThinkingOff
	}
	return pr, nil
}

// Stream 解密对应供应商的 API Key 并委托 llm 适配器发起流式调用.
func (p *Port) Stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error) {
	prov, err := p.Store.Provider(ctx, req.Profile.Provider)
	if errors.Is(err, store.ErrNotFound) {
		return loop.Reply{}, fmt.Errorf("%w: model %s", errModelGone, req.Profile.Model)
	}
	if err != nil {
		return loop.Reply{}, err
	}
	apiKey, err := secret.Decrypt(p.Key, prov.APIKeyEnc)
	if err != nil {
		return loop.Reply{}, err
	}
	p.mu.Lock()
	cfg := p.LLM
	p.mu.Unlock()
	adapter, err := llm.New(req.Profile, prov.BaseURL, apiKey, cfg)
	if err != nil {
		return loop.Reply{}, err
	}
	return adapter.Stream(ctx, req, onEvent)
}

// RequestBody 构造发给供应商的原始请求体, 不实际发送请求.
func (p *Port) RequestBody(ctx context.Context, req loop.Request) ([]byte, error) {
	return llm.RequestBody(ctx, req)
}

// errModelGone 表示模型已不在任何供应商下 (供应商已删除, 或供应商不再列出它), 可由其他模型接替 (见 failure).
var errModelGone = errors.New("the model is no longer provided: its provider was deleted or no longer lists it")

func noProvider(err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("no model provider is available; add one in the provider settings")
	}
	return fmt.Errorf("no model provider is available: %w", err)
}
