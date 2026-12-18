package harness

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// UsageTitle 为会话自动命名调用的用量种类.
const UsageTitle = "title"

// Completion 定义旁路单轮调用参数 (无工具, 不写入会话历史).
type Completion struct {
	// SessionID 指定模型解析依据及用量归属会话; 为 0 时取默认模型, 用量记在 WorkspaceID 与 Role 名下.
	SessionID   int64
	WorkspaceID int64
	Role        string
	Kind        string
	System      string
	Prompt      string
	// MaxOutput 为输出上限 (0 用画像默认); 仅当画像支持关闭思考 (ThinkingOff 非空) 时生效, 避免思考耗尽预算.
	MaxOutput int
}

// Complete 按会话下轮模型 (无会话时取默认模型) 执行无工具, 关闭思考的单轮调用并汇总文本回复, 用量按 Kind 异步容错记账; 模型未配置时返回 ErrNoModel.
// 与会话轮次同一套接替: 调用前该模型在冷却中就换用接替模型, 调用失败且原因可接替时 (先将其冷却) 接替一次再调; 旁路调用不改会话的模型, 也不记失败请求.
func (h *Harness) Complete(ctx context.Context, c Completion) (string, error) {
	var model string
	u := store.Usage{WorkspaceID: c.WorkspaceID, Role: c.Role, Kind: c.Kind}
	if c.SessionID > 0 {
		s, err := h.st.Session(ctx, c.SessionID)
		if err != nil {
			return "", err
		}
		r, _ := h.catalog.Role(s.Role)
		model, _, _ = effective(s, r)
		u = store.Usage{SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, Kind: c.Kind}
	}
	profile, err := h.model.Resolve(ctx, model)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoModel, err)
	}
	build := func(p loop.Profile) loop.Request {
		req := loop.Request{
			Profile: p, Thinking: "disabled", Effort: "low",
			Messages: []loop.Message{{Role: "user", Parts: []loop.Part{{Type: "text", Text: c.Prompt}}}},
		}
		if p.ThinkingOff != "" {
			req.MaxOutput = c.MaxOutput
		}
		if c.System != "" {
			req.System = []string{c.System}
		}
		return req
	}
	req := build(profile)
	tokens := loop.ContextTokens(loop.Spec{System: req.System}, req.Messages)
	if next, _, ok := h.model.Fallback(ctx, profile, nil, tokens); ok {
		profile, req = next, build(next)
	}
	reply, err := h.model.Stream(ctx, req, func(loop.Event) error { return nil })
	if err != nil {
		next, _, ok := h.model.Fallback(ctx, profile, err, tokens)
		if !ok {
			return "", fmt.Errorf("call the model: %w", err)
		}
		profile = next
		if reply, err = h.model.Stream(ctx, build(next), func(loop.Event) error { return nil }); err != nil {
			return "", fmt.Errorf("call the model: %w", err)
		}
	}
	u.Model = profile.Model
	u.Input, u.Output, u.CacheRead, u.CacheWrite, u.Reasoning = reply.Usage.Input, reply.Usage.Output, reply.Usage.CacheRead, reply.Usage.CacheWrite, reply.Usage.Reasoning
	if err := h.st.RecordUsage(context.WithoutCancel(ctx), u); err != nil {
		slog.Warn("record usage", "kind", c.Kind, "session", u.SessionID, "err", err)
	}
	var b strings.Builder
	for _, p := range reply.Parts {
		if p.Type == "text" {
			b.WriteString(p.Text)
		}
	}
	return b.String(), nil
}
