package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

type openaiProvider struct {
	client openai.Client
}

// newOpenAI 构造 OpenAI 适配器并关闭 SDK 内置重试, 统一由外层 guarded 控制重试.
func newOpenAI(baseURL, apiKey string, hc *http.Client) adapter {
	opts := append(openAIOptions(baseURL, apiKey), option.WithMaxRetries(0))
	if hc != nil {
		opts = append(opts, option.WithHTTPClient(hc))
	}
	return &openaiProvider{client: openai.NewClient(opts...)}
}

// openAIOptions 显式设置 baseURL, 防止进程环境变量 OPENAI_BASE_URL 覆盖路由.
func openAIOptions(baseURL, apiKey string) []option.RequestOption {
	base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if base == "" {
		base = "https://api.openai.com/v1"
	}
	opts := []option.RequestOption{option.WithBaseURL(base)}
	if apiKey != "" {
		opts = append(opts, option.WithAPIKey(apiKey))
	}
	return opts
}

func (p *openaiProvider) stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error) {
	params := openai.ChatCompletionNewParams{
		Model:         shared.ChatModel(req.Profile.Model),
		Messages:      openAIMessages(req.System, req.Messages),
		Tools:         openAITools(req.Tools),
		StreamOptions: openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)},
	}
	if req.Effort != "" {
		params.ReasoningEffort = shared.ReasoningEffort(req.Effort)
	}
	if limit := req.OutputLimit(); limit > 0 {
		params.MaxCompletionTokens = openai.Int(int64(limit))
	}

	stream := p.client.Chat.Completions.NewStreaming(ctx, params)
	defer stream.Close()

	var acc openai.ChatCompletionAccumulator
	tools := map[int64]string{} // 工具调用序号 -> 工具名 (名称仅出现在首个分片)
	for stream.Next() {
		chunk := stream.Current()
		acc.AddChunk(chunk)
		if len(chunk.Choices) == 0 {
			continue
		}
		if text := chunk.Choices[0].Delta.Content; text != "" {
			if err := onEvent(loop.Event{Kind: "text", Text: text}); err != nil {
				return loop.Reply{}, err
			}
		}
		for _, tc := range chunk.Choices[0].Delta.ToolCalls {
			if tc.Function.Name != "" {
				tools[tc.Index] = tc.Function.Name
			}
			if tc.Function.Arguments == "" {
				continue
			}
			if err := onEvent(loop.Event{Kind: "tool_input", Name: tools[tc.Index], Text: tc.Function.Arguments}); err != nil {
				return loop.Reply{}, err
			}
		}
	}
	if err := stream.Err(); err != nil {
		return loop.Reply{}, fmt.Errorf("openai stream: %w", openAIError(err))
	}

	reply := loop.Reply{
		Stop: loop.StopEnd,
		Usage: loop.Usage{
			Input:     int(acc.Usage.PromptTokens),
			Output:    int(acc.Usage.CompletionTokens),
			CacheRead: int(acc.Usage.PromptTokensDetails.CachedTokens),
			Reasoning: int(acc.Usage.CompletionTokensDetails.ReasoningTokens),
		},
	}
	if len(acc.Choices) == 0 {
		return reply, nil
	}
	choice := acc.Choices[0]
	if choice.Message.Content != "" {
		reply.Parts = append(reply.Parts, loop.Part{Type: "text", Text: choice.Message.Content})
	}
	for _, c := range choice.Message.ToolCalls {
		in := json.RawMessage(c.Function.Arguments)
		if len(in) == 0 {
			in = json.RawMessage("{}")
		}
		reply.Parts = append(reply.Parts, loop.Part{
			Type: "tool_call", ToolUseID: c.ID, Name: c.Function.Name, Input: in,
		})
	}
	reply.Stop, reply.Refusal = stopOpenAI(choice)
	return reply, nil
}

// openAIError 将响应体中的服务端错误详情拼入 SDK 错误.
func openAIError(err error) error {
	var apiErr *openai.Error
	if !errors.As(err, &apiErr) {
		return err
	}
	detail := apiErr.Message
	if detail == "" {
		detail = strings.TrimSpace(apiErr.RawJSON())
	}
	if detail == "" || detail == "{}" {
		return err
	}
	return fmt.Errorf("%w: %s", err, detail)
}

func openAIMessages(system []string, msgs []loop.Message) []openai.ChatCompletionMessageParamUnion {
	var out []openai.ChatCompletionMessageParamUnion
	if s := strings.TrimSpace(strings.Join(system, "\n\n")); s != "" {
		out = append(out, openai.SystemMessage(s))
	}
	for _, m := range msgs {
		if m.Role == "system" || m.Role == "developer" {
			var texts []string
			for _, p := range m.Parts {
				if p.Type == "text" && p.Text != "" {
					texts = append(texts, p.Text)
				}
			}
			if len(texts) == 0 {
				continue
			}
			if text := strings.Join(texts, "\n\n"); m.Role == "system" {
				out = append(out, openai.SystemMessage(text))
			} else {
				out = append(out, openai.DeveloperMessage(text))
			}
			continue
		}
		if m.Role == "assistant" {
			var texts []string
			var calls []openai.ChatCompletionMessageToolCallUnionParam
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					if p.Text != "" {
						texts = append(texts, p.Text)
					}
				case "tool_call":
					calls = append(calls, openai.ChatCompletionMessageToolCallUnionParam{
						OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
							ID: p.ToolUseID,
							Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
								Name:      p.Name,
								Arguments: string(p.Input),
							},
						},
					})
				}
			}
			if len(texts) == 0 && len(calls) == 0 {
				continue // 跳过空助手消息
			}
			assistant := openai.ChatCompletionAssistantMessageParam{ToolCalls: calls}
			if len(texts) > 0 {
				assistant.Content.OfString = openai.String(strings.Join(texts, "\n\n"))
			}
			out = append(out, openai.ChatCompletionMessageParamUnion{OfAssistant: &assistant})
			continue
		}
		var texts []string
		var media []openai.ChatCompletionContentPartUnionParam
		var tools []openai.ChatCompletionMessageParamUnion
		addMedia := func(items []loop.Media) {
			for _, md := range items {
				if len(md.Data) == 0 {
					texts = append(texts, mediaNote(md))
					continue
				}
				url := "data:" + md.MediaType + ";base64," + base64.StdEncoding.EncodeToString(md.Data)
				if md.IsPDF() {
					media = append(media, openai.FileContentPart(openai.ChatCompletionContentPartFileFileParam{
						FileData: openai.String(url), Filename: openai.String(path.Base(md.Path)),
					}))
					continue
				}
				media = append(media, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{URL: url}))
			}
		}
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				if p.Text != "" {
					texts = append(texts, p.Text)
				}
			case "compaction":
				texts = append(texts, loop.CompactionText(p))
			case "tool_result":
				tools = append(tools, openai.ToolMessage(openAIToolOutput(p), p.ToolUseID))
				// OpenAI tool 消息仅支持文本, 附带媒体顺延至随后的 user 消息.
				if len(p.Media) > 0 {
					texts = append(texts, "Images and PDFs attached to the result of call "+p.ToolUseID+":")
					addMedia(p.Media)
				}
			case "media":
				addMedia(p.Media)
			}
		}
		// OpenAI 要求带 tool_calls 的 assistant 消息紧跟对应 tool 消息, 因此 tool 结果排在附加文本与媒体之前.
		out = append(out, tools...)
		switch {
		case len(media) > 0:
			parts := []openai.ChatCompletionContentPartUnionParam{}
			if len(texts) > 0 {
				parts = append(parts, openai.TextContentPart(strings.Join(texts, "\n\n")))
			}
			out = append(out, openai.UserMessage(append(parts, media...)))
		case len(texts) > 0:
			out = append(out, openai.UserMessage(strings.Join(texts, "\n\n")))
		}
	}
	return out
}

// openAIToolOutput 格式化工具结果文本; OpenAI tool 消息无错误字段, 错误结果按 Claude Code 约定包裹 <tool_use_error>.
func openAIToolOutput(p loop.Part) string {
	if p.IsError {
		return "<tool_use_error>" + p.Output + "</tool_use_error>"
	}
	return p.Output
}

func openAITools(tools []loop.ToolSpec) []openai.ChatCompletionToolUnionParam {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openai.ChatCompletionToolUnionParam, 0, len(tools))
	for _, t := range tools {
		fn := shared.FunctionDefinitionParam{Name: t.Name}
		if t.Description != "" {
			fn.Description = openai.String(t.Description)
		}
		if len(t.Schema) > 0 {
			_ = json.Unmarshal(t.Schema, &fn.Parameters)
		}
		out = append(out, openai.ChatCompletionFunctionTool(fn))
	}
	return out
}
