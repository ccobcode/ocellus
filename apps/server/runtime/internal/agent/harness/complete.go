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

// Completion 定义会话旁路单轮调用参数 (无工具, 不写入会话历史).
type Completion struct {
	// SessionID 指定模型解析依据及用量归属会话.
	SessionID int64
	Kind      string
	System    string
	Prompt    string
	// MaxOutput 为输出上限 (0 用画像默认); 仅当画像支持关闭思考 (ThinkingOff 非空) 时生效, 避免思考耗尽预算.
	MaxOutput int
}

// Complete 按会话下轮模型执行无工具, 关闭思考的单轮调用并汇总文本回复, 用量按 Kind 异步容错记账; 模型未配置时返回 ErrNoModel.
func (h *Harness) Complete(ctx context.Context, c Completion) (string, error) {
	s, err := h.st.Session(ctx, c.SessionID)
	if err != nil {
		return "", err
	}
	r, _ := h.catalog.Role(s.Role)
	model, _, _ := effective(s, r)
	u := store.Usage{SessionID: s.ID, RootSessionID: s.RootSessionID, WorkspaceID: s.WorkspaceID, Role: s.Role, Kind: c.Kind}
	profile, err := h.model.Resolve(ctx, model)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrNoModel, err)
	}
	req := loop.Request{
		Profile: profile, Thinking: "disabled", Effort: "low",
		Messages: []loop.Message{{Role: "user", Parts: []loop.Part{{Type: "text", Text: c.Prompt}}}},
	}
	if profile.ThinkingOff != "" {
		req.MaxOutput = c.MaxOutput
	}
	if c.System != "" {
		req.System = []string{c.System}
	}
	reply, err := h.model.Stream(ctx, req, func(loop.Event) error { return nil })
	if err != nil {
		return "", fmt.Errorf("call the model: %w", err)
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
