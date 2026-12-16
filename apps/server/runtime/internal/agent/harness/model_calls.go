package harness

import (
	"context"
	"encoding/json"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// ModelCall 表示会话单次模型调用记录 (以历史回复, 压缩摘要或关联失败请求的错误消息定位).
type ModelCall struct {
	Seq       int       `json:"seq"`
	Kind      string    `json:"kind"` // turn | compaction
	Failed    bool      `json:"failed,omitempty"`
	Model     string    `json:"model,omitempty"`
	Stop      string    `json:"stop,omitempty"`
	Input     int       `json:"input_tokens"`
	Output    int       `json:"output_tokens"`
	Tools     []string  `json:"tools,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ModelRequest 为按当前会话配置重建的模型请求.
type ModelRequest = loop.Request

// ModelCalls 按倒序返回会话模型调用记录.
func (h *Harness) ModelCalls(ctx context.Context, id int64) ([]ModelCall, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	msgs, err := h.st.CallMessages(ctx, id)
	if err != nil {
		return nil, err
	}
	failed, err := h.st.FailedRequestKinds(ctx, id)
	if err != nil {
		return nil, err
	}
	out := []ModelCall{}
	for _, m := range msgs {
		if c, ok := modelCallOf(m, failed); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// ModelRequest 基于历史消息与当前 Role/工作空间配置重建第 seq 条调用请求; 历史实际发出的原始请求仅保留于 FailedRequests.
func (h *Harness) ModelRequest(ctx context.Context, id int64, seq int) (ModelRequest, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return ModelRequest{}, err
	}
	msgs, err := h.st.Messages(ctx, id, seq-1, 1)
	if err != nil {
		return ModelRequest{}, err
	}
	failed, err := h.st.FailedRequestKinds(ctx, id)
	if err != nil {
		return ModelRequest{}, err
	}
	if len(msgs) == 0 || msgs[0].Seq != seq {
		return ModelRequest{}, ErrNotFound
	}
	c, ok := modelCallOf(msgs[0], failed)
	if !ok {
		return ModelRequest{}, ErrNotFound
	}
	r, ok := h.sessionRole(ctx, s)
	if !ok {
		return ModelRequest{}, ErrRoleGone
	}
	spec, err := h.requestSpec(ctx, &sessionEnv{h: h, s: s, r: r}, nil)
	if err != nil {
		return ModelRequest{}, err
	}
	hist, err := h.st.RunMessagesBefore(ctx, id, seq)
	if err != nil {
		return ModelRequest{}, err
	}
	return loop.RequestAt(spec, toLoopMessages(h.life.history(s, hist)), c.Kind == "compaction"), nil
}

func modelCallOf(m session.Message, failed map[int]string) (ModelCall, bool) {
	c := ModelCall{Seq: m.Seq, Kind: "turn", CreatedAt: m.CreatedAt}
	if m.Kind == kindError {
		kind, ok := failed[m.Seq]
		c.Kind, c.Failed = kind, true
		return c, ok
	}
	var parts []loop.Part
	_ = json.Unmarshal(m.Parts, &parts)
	for _, p := range parts {
		switch p.Type {
		case "compaction":
			c.Kind = "compaction"
		case "tool_call":
			c.Tools = append(c.Tools, p.Name)
		}
	}
	if c.Kind == "compaction" {
		return c, true
	}
	var meta loop.MessageMeta
	if m.Role != "assistant" || len(m.Meta) == 0 || json.Unmarshal(m.Meta, &meta) != nil {
		return c, false
	}
	c.Model, c.Stop, c.Input, c.Output = meta.Model, meta.Stop, meta.Usage.Input, meta.Usage.Output
	return c, true
}
