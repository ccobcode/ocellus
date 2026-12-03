package llm

import (
	"context"
	"fmt"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/openai/openai-go/v3"
)

// RemoteModel 描述供应商返回的模型条目及能力画像 (JSON 键与供应商模型配置一致, 缺失项保持零值或 nil).
type RemoteModel struct {
	ID            string  `json:"id"`
	Name          string  `json:"name,omitempty"`
	ContextWindow int     `json:"context_window,omitempty"`
	MaxTokens     int     `json:"max_tokens,omitempty"`
	Images        *bool   `json:"images,omitempty"`
	PDF           *bool   `json:"pdf,omitempty"`
	ThinkingOn    *string `json:"thinking_on,omitempty"`
	ThinkingOff   *string `json:"thinking_off,omitempty"`
}

// ListModels 拉取供应商模型列表; baseURL 约定与调用一致 (anthropic 不含 /v1, openai 含 /v1).
func ListModels(ctx context.Context, kind, baseURL, apiKey string) ([]RemoteModel, error) {
	switch kind {
	case "anthropic":
		client := anthropic.NewClient(anthropicOptions(baseURL, apiKey)...)
		page, err := client.Models.List(ctx, anthropic.ModelListParams{Limit: anthropic.Int(1000)})
		if err != nil {
			return nil, err
		}
		out := make([]RemoteModel, 0, len(page.Data))
		for _, m := range page.Data {
			out = addModel(out, anthropicModel(m))
		}
		return out, nil
	case "openai":
		client := openai.NewClient(openAIOptions(baseURL, apiKey)...)
		page, err := client.Models.List(ctx)
		if err != nil {
			return nil, openAIError(err)
		}
		out := make([]RemoteModel, 0, len(page.Data))
		for _, m := range page.Data {
			out = addModel(out, RemoteModel{ID: m.ID})
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported protocol: %s", kind)
	}
}

func addModel(out []RemoteModel, m RemoteModel) []RemoteModel {
	if m.ID == "" {
		return out
	}
	if m.Name == m.ID {
		m.Name = ""
	}
	return append(out, m)
}

// anthropicModel 将 Anthropic Models API 条目转为 RemoteModel (思考开启取 adaptive, 关闭优先 disabled 其次 between_tools).
func anthropicModel(m anthropic.ModelInfo) RemoteModel {
	r := RemoteModel{ID: m.ID, Name: m.DisplayName}
	if m.JSON.MaxInputTokens.Valid() {
		r.ContextWindow = int(m.MaxInputTokens)
	}
	if m.JSON.MaxTokens.Valid() {
		r.MaxTokens = int(m.MaxTokens)
	}
	if !m.JSON.Capabilities.Valid() {
		return r
	}
	c := m.Capabilities
	if c.JSON.ImageInput.Valid() {
		r.Images = &c.ImageInput.Supported
	}
	if c.JSON.PDFInput.Valid() {
		r.PDF = &c.PDFInput.Supported
	}
	if c.JSON.Thinking.Valid() {
		types := c.Thinking.Types
		var on, off string
		if c.Thinking.Supported && types.Adaptive.Supported {
			on = "adaptive"
		}
		switch {
		case !c.Thinking.Supported:
		case types.Disabled.Supported:
			off = "disabled"
		case types.BetweenTools.Supported:
			off = "between_tools"
		}
		r.ThinkingOn, r.ThinkingOff = &on, &off
	}
	return r
}
