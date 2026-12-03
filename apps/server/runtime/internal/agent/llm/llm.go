// Package llm 实现模型提供方适配层 (Anthropic Messages 与 OpenAI Chat Completions 官方 SDK), 仅遵循标准协议并依赖 loop 类型.
package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/openai/openai-go/v3"
)

// adapter 封装单家供应商的流式调用实现, 经 guarded 统一添加超时, 重试与失败现场捕获.
type adapter interface {
	stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error)
}

// New 按画像格式构造提供方并包装超时与重试 (见 Config).
func New(p loop.Profile, baseURL, apiKey string, cfg Config) (loop.Provider, error) {
	cfg = cfg.normalized()
	inner, err := newAdapter(p.Format, baseURL, apiKey, httpClient(cfg))
	if err != nil {
		return nil, err
	}
	return &guarded{inner: inner, cfg: cfg, format: p.Format}, nil
}

func newAdapter(format, baseURL, apiKey string, hc *http.Client) (adapter, error) {
	switch format {
	case "anthropic":
		return newAnthropic(baseURL, apiKey, hc), nil
	case "openai":
		return newOpenAI(baseURL, apiKey, hc), nil
	}
	return nil, fmt.Errorf("unsupported LLM format %q (want anthropic or openai)", format)
}

var errDryRun = errors.New("dry run")

// RequestBody 经真实适配器与 SDK 序列化请求体并在传输层截断发出, 媒体内容替换为占位符.
func RequestBody(ctx context.Context, req loop.Request) ([]byte, error) {
	var body []byte
	a, err := newAdapter(req.Profile.Format, "", "dry-run", &http.Client{Transport: dryRun{body: &body}})
	if err != nil {
		return nil, err
	}
	_, err = a.stream(ctx, req, func(loop.Event) error { return nil })
	if body == nil {
		if err == nil {
			err = errors.New("the adapter did not send a request")
		}
		return nil, err
	}
	return stripMedia(body), nil
}

// dryRun 在传输层捕获请求体后中止发送.
type dryRun struct{ body *[]byte }

func (d dryRun) RoundTrip(r *http.Request) (*http.Response, error) {
	b := []byte{}
	if r.Body != nil {
		var err error
		b, err = io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return nil, err
		}
	}
	*d.body = b
	return nil, errDryRun
}

// stopAnthropic 将 Anthropic stop_reason 映射为 loop 停止常量 (未知值归为 StopEnd).
func stopAnthropic(msg anthropic.Message) (stop, refusal string) {
	switch msg.StopReason {
	case anthropic.StopReasonToolUse:
		return loop.StopToolUse, ""
	case anthropic.StopReasonMaxTokens:
		return loop.StopMaxTokens, ""
	case anthropic.StopReasonModelContextWindowExceeded:
		return loop.StopContextWindow, ""
	case anthropic.StopReasonRefusal:
		d := msg.StopDetails
		switch {
		case d.Explanation != "" && d.Category != "":
			return loop.StopRefusal, fmt.Sprintf("%s (%s)", d.Explanation, d.Category)
		case d.Explanation != "":
			return loop.StopRefusal, d.Explanation
		}
		return loop.StopRefusal, string(d.Category)
	}
	return loop.StopEnd, ""
}

// stopOpenAI 将 OpenAI finish_reason 与 refusal 映射为 loop 停止常量 (未知值归为 StopEnd).
func stopOpenAI(c openai.ChatCompletionChoice) (stop, refusal string) {
	if c.Message.Refusal != "" {
		return loop.StopRefusal, c.Message.Refusal
	}
	switch c.FinishReason {
	case "tool_calls", "function_call":
		return loop.StopToolUse, ""
	case "length":
		return loop.StopMaxTokens, ""
	case "content_filter":
		return loop.StopRefusal, "content_filter"
	}
	return loop.StopEnd, ""
}

func mediaNote(m loop.Media) string {
	kind := "image"
	if m.IsPDF() {
		kind = "PDF"
	}
	return fmt.Sprintf("[%s %s: %s]", kind, m.Path, m.Note)
}
