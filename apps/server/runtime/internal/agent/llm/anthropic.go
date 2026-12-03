package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/anthropics/anthropic-sdk-go/option"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

type anthropicProvider struct {
	client anthropic.Client
}

// newAnthropic 构造 Anthropic 适配器并关闭 SDK 内置重试, 统一由外层 guarded 控制重试.
func newAnthropic(baseURL, apiKey string, hc *http.Client) adapter {
	opts := append(anthropicOptions(baseURL, apiKey), option.WithMaxRetries(0))
	if hc != nil {
		opts = append(opts, option.WithHTTPClient(hc))
	}
	return &anthropicProvider{client: anthropic.NewClient(opts...)}
}

// anthropicOptions 沿用 Anthropic SDK 约定: baseURL 不含 /v1.
func anthropicOptions(baseURL, apiKey string) []option.RequestOption {
	opts := []option.RequestOption{}
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	if base := strings.TrimRight(strings.TrimSpace(baseURL), "/"); base != "" {
		opts = append(opts, option.WithBaseURL(base))
	}
	return opts
}

func (p *anthropicProvider) stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error) {
	// Anthropic Messages API 要求必填 max_tokens, 上限由模型端口画像提供.
	limit := req.OutputLimit()
	if limit <= 0 {
		return loop.Reply{}, fmt.Errorf("the anthropic-format model %s has no output limit", req.Profile.Model)
	}
	params := anthropic.MessageNewParams{
		Model:     anthropic.Model(req.Profile.Model),
		MaxTokens: int64(limit),
		System:    anthropicSystem(req.System),
		Messages:  anthropicMessages(req.Messages),
		Tools:     anthropicTools(req.Tools),
	}
	params.Thinking = anthropicThinking(req)
	if req.Effort != "" {
		params.OutputConfig = anthropic.OutputConfigParam{Effort: anthropic.OutputConfigEffort(req.Effort)}
	}

	stream := p.client.Messages.NewStreaming(ctx, params)
	defer stream.Close()
	msg := anthropic.Message{}
	tools := map[int64]string{} // 内容块序号 -> 工具名
	for stream.Next() {
		ev := stream.Current()
		msg.Accumulate(ev)
		if s, ok := ev.AsAny().(anthropic.ContentBlockStartEvent); ok && s.ContentBlock.Type == "tool_use" {
			tools[s.Index] = s.ContentBlock.Name
		}
		if d, ok := ev.AsAny().(anthropic.ContentBlockDeltaEvent); ok {
			switch delta := d.Delta.AsAny().(type) {
			case anthropic.TextDelta:
				if err := onEvent(loop.Event{Kind: "text", Text: delta.Text}); err != nil {
					return loop.Reply{}, err
				}
			case anthropic.ThinkingDelta:
				if err := onEvent(loop.Event{Kind: "thinking", Text: delta.Thinking}); err != nil {
					return loop.Reply{}, err
				}
			case anthropic.InputJSONDelta:
				if delta.PartialJSON == "" {
					continue
				}
				if err := onEvent(loop.Event{Kind: "tool_input", Name: tools[d.Index], Text: delta.PartialJSON}); err != nil {
					return loop.Reply{}, err
				}
			}
		}
	}
	if err := stream.Err(); err != nil {
		return loop.Reply{}, fmt.Errorf("anthropic stream: %w", err)
	}

	reply := loop.Reply{
		Usage: loop.Usage{
			Input:      int(msg.Usage.InputTokens + msg.Usage.CacheReadInputTokens + msg.Usage.CacheCreationInputTokens),
			Output:     int(msg.Usage.OutputTokens),
			CacheRead:  int(msg.Usage.CacheReadInputTokens),
			CacheWrite: int(msg.Usage.CacheCreationInputTokens),
		},
	}
	reply.Stop, reply.Refusal = stopAnthropic(msg)
	for _, block := range msg.Content {
		switch b := block.AsAny().(type) {
		case anthropic.TextBlock:
			if b.Text != "" {
				reply.Parts = append(reply.Parts, loop.Part{Type: "text", Text: b.Text})
			}
		case anthropic.ThinkingBlock:
			reply.Parts = append(reply.Parts, loop.Part{Type: "thinking", Text: b.Thinking, Signature: b.Signature})
		case anthropic.RedactedThinkingBlock:
			reply.Parts = append(reply.Parts, loop.Part{Type: "redacted_thinking", Data: b.Data})
		case anthropic.ToolUseBlock:
			reply.Parts = append(reply.Parts, loop.Part{
				Type: "tool_call", ToolUseID: b.ID, Name: b.Name, Input: json.RawMessage(b.JSON.Input.Raw()),
			})
		}
	}
	return reply, nil
}

// anthropicThinking 根据本轮思考设置与画像构造 thinking 参数, 未配置时省略.
func anthropicThinking(req loop.Request) anthropic.ThinkingConfigParamUnion {
	var kind string
	switch req.Thinking {
	case "enabled":
		kind = req.Profile.ThinkingOn
	case "disabled":
		kind = req.Profile.ThinkingOff
	}
	switch kind {
	case "adaptive":
		return anthropic.ThinkingConfigParamUnion{OfAdaptive: &anthropic.ThinkingConfigAdaptiveParam{}}
	case "disabled":
		return anthropic.ThinkingConfigParamUnion{OfDisabled: &anthropic.ThinkingConfigDisabledParam{}}
	case "between_tools":
		return anthropic.ThinkingConfigParamUnion{OfBetweenTools: &anthropic.ThinkingConfigBetweenToolsParam{}}
	}
	return anthropic.ThinkingConfigParamUnion{}
}

func anthropicSystem(system []string) []anthropic.TextBlockParam {
	if len(system) == 0 {
		return nil
	}
	out := make([]anthropic.TextBlockParam, 0, len(system))
	for _, s := range system {
		if strings.TrimSpace(s) != "" {
			out = append(out, anthropic.TextBlockParam{Text: s})
		}
	}
	if len(out) > 0 {
		out[len(out)-1].CacheControl = anthropic.NewCacheControlEphemeralParam()
	}
	return out
}

func anthropicMessages(msgs []loop.Message) []anthropic.MessageParam {
	out := make([]anthropic.MessageParam, 0, len(msgs))
	for _, m := range msgs {
		blocks := make([]anthropic.ContentBlockParamUnion, 0, len(m.Parts))
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				if p.Text != "" {
					blocks = append(blocks, anthropic.NewTextBlock(p.Text))
				}
			case "thinking":
				if p.Signature != "" {
					blocks = append(blocks, anthropic.NewThinkingBlock(p.Signature, p.Text))
				}
			case "redacted_thinking":
				blocks = append(blocks, anthropic.NewRedactedThinkingBlock(p.Data))
			case "compaction":
				blocks = append(blocks, anthropic.NewTextBlock(loop.CompactionText(p)))
			case "tool_call":
				blocks = append(blocks, anthropic.NewToolUseBlock(p.ToolUseID, p.Input, p.Name))
			case "tool_result":
				blocks = append(blocks, anthropicToolResult(p))
			case "media":
				for _, m := range p.Media {
					blocks = append(blocks, anthropicMedia(m))
				}
			}
		}
		if len(blocks) == 0 {
			continue
		}
		switch m.Role {
		case "assistant":
			out = append(out, anthropic.NewAssistantMessage(blocks...))
		case "system", "developer":
			// Anthropic 无 developer 角色, 统一映射为 system.
			out = append(out, anthropic.MessageParam{Role: anthropic.MessageParamRoleSystem, Content: blocks})
		default:
			out = append(out, anthropic.NewUserMessage(blocks...))
		}
	}
	// 在末条消息最后一个支持缓存控制的内容块上设置提示缓存断点 (跳过不支持缓存的思考块).
	if n := len(out); n > 0 {
		blocks := out[n-1].Content
		for i := len(blocks) - 1; i >= 0; i-- {
			if cc := blocks[i].GetCacheControl(); cc != nil {
				*cc = anthropic.NewCacheControlEphemeralParam()
				break
			}
		}
	}
	return out
}

func anthropicMedia(m loop.Media) anthropic.ContentBlockParamUnion {
	if len(m.Data) == 0 {
		return anthropic.NewTextBlock(mediaNote(m))
	}
	data := base64.StdEncoding.EncodeToString(m.Data)
	if m.IsPDF() {
		return anthropic.NewDocumentBlock(anthropic.Base64PDFSourceParam{Data: data})
	}
	return anthropic.NewImageBlockBase64(m.MediaType, data)
}

func anthropicToolResult(p loop.Part) anthropic.ContentBlockParamUnion {
	b := anthropic.NewToolResultBlock(p.ToolUseID, p.Output, p.IsError)
	for _, m := range p.Media {
		switch blk := anthropicMedia(m); {
		case blk.OfImage != nil:
			b.OfToolResult.Content = append(b.OfToolResult.Content, anthropic.ToolResultBlockParamContentUnion{OfImage: blk.OfImage})
		case blk.OfDocument != nil:
			b.OfToolResult.Content = append(b.OfToolResult.Content, anthropic.ToolResultBlockParamContentUnion{OfDocument: blk.OfDocument})
		default:
			b.OfToolResult.Content = append(b.OfToolResult.Content, anthropic.ToolResultBlockParamContentUnion{OfText: blk.OfText})
		}
	}
	return b
}

func anthropicTools(tools []loop.ToolSpec) []anthropic.ToolUnionParam {
	if len(tools) == 0 {
		return nil
	}
	out := make([]anthropic.ToolUnionParam, 0, len(tools))
	for _, t := range tools {
		schema := anthropic.ToolInputSchemaParam{}
		if len(t.Schema) > 0 {
			_ = json.Unmarshal(t.Schema, &schema)
		}
		param := anthropic.ToolParam{Name: t.Name, InputSchema: schema}
		if t.Description != "" {
			param.Description = anthropic.String(t.Description)
		}
		out = append(out, anthropic.ToolUnionParam{OfTool: &param})
	}
	return out
}
