package loop

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// 续跑时从最近一条摘要起截取历史, 摘要之前的 system / developer 指令按原顺序留在摘要前面.
func TestSinceCompactionKeepsInstructions(t *testing.T) {
	msg := func(role, text string) Message { return Message{Role: role, Parts: []Part{{Type: "text", Text: text}}} }
	summary := Message{Role: "user", Parts: []Part{{Type: "compaction", Summary: "s"}}}
	got := sinceCompaction([]Message{
		msg("system", "a"), msg("user", "b"), msg("assistant", "c"), msg("developer", "d"), summary, msg("user", "e"),
	})
	want := []string{"system:a", "developer:d", "user:", "user:e"}
	if len(got) != len(want) {
		t.Fatalf("got %d messages: %+v", len(got), got)
	}
	for i, m := range got {
		if s := m.Role + ":" + m.Parts[0].Text; s != want[i] {
			t.Fatalf("[%d] = %s, want %s", i, s, want[i])
		}
	}
}

// 上下文的大小是最近一条带用量的回复的 input+output 加上之后各条消息的估算; 没有带用量的回复时全量估算, 连同系统提示与工具定义.
// 图片每张按一份估, 知道页数的 PDF 按页估.
func TestContextTokens(t *testing.T) {
	spec := Spec{System: []string{strings.Repeat("s", 300)}, Tools: []Tool{{Name: "T", Description: strings.Repeat("d", 299)}}}
	user := Message{Role: "user", Parts: []Part{{Type: "text", Text: strings.Repeat("u", 600)}}}
	measured := Message{Role: "assistant", Meta: &MessageMeta{Usage: Usage{Input: 1000, Output: 50}}, Parts: []Part{{Type: "text", Text: "ok"}}}
	unmeasured := Message{Role: "assistant", Meta: &MessageMeta{}, Parts: []Part{{Type: "text", Text: strings.Repeat("a", 300)}}}
	results := Message{Role: "user", Parts: []Part{
		{Type: "tool_result", Output: strings.Repeat("r", 3000)},
		{Type: "media", Media: []Media{{Path: "a.png"}, {Path: "b.pdf"}}},
	}}
	pdf := Message{Role: "user", Parts: []Part{{Type: "media", Media: []Media{{Path: "c.pdf", MediaType: "application/pdf", Pages: 12}}}}}
	for _, c := range []struct {
		name string
		msgs []Message
		want int
	}{
		{"用量加之后的估算", []Message{user, measured, results}, 1050 + 1000 + 2*mediaTokens},
		{"最近一条带用量的为准", []Message{user, measured, results, unmeasured}, 1050 + 1000 + 2*mediaTokens + 100},
		{"没有用量时全量估算, 连同系统提示与工具", []Message{user, unmeasured}, 200 + 100 + 200},
		{"PDF 按页估", []Message{user, measured, pdf}, 1050 + 12*pdfPageTokens},
	} {
		if got := ContextTokens(spec, c.msgs); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// 一批大的工具结果在发给模型之前就触发压缩: 上次的用量加上新结果的估算越过了阈值.
func TestABatchOfLargeResultsIsCompactedBeforeItIsSent(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		switch {
		case summary(req):
			return say("<summary>s</summary>"), nil
		case n == 0:
			return Reply{Stop: StopToolUse, Parts: []Part{callEcho("a", `{}`)}, Usage: Usage{Input: 1000, Output: 10}}, nil
		}
		return say("done"), nil
	}}
	r := runRound(t, m, func(s *Spec) {
		s.Profile.Window = 50_000 // 阈值 50K - 8K - 13K = 29K
		s.Tools[0].Call = func(context.Context, json.RawMessage) ToolResult {
			return ToolResult{Output: strings.Repeat("x", 100_000)}
		}
	})
	if r.res.End != EndNatural || len(m.reqs) != 3 || !summary(m.reqs[1]) {
		t.Fatalf("第二次调用之前压缩: %+v, %d 次调用", r.res, len(m.reqs))
	}
}

// 不报用量的供应商照样会压缩: 全量估算越过阈值.
func TestAProviderWithoutUsageIsStillCompacted(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		switch {
		case summary(req):
			return say("<summary>s</summary>"), nil
		case n == 0:
			return Reply{Stop: StopToolUse, Parts: []Part{callEcho("a", `{}`)}}, nil
		}
		return say("done"), nil
	}}
	r := runRound(t, m, func(s *Spec) {
		s.Profile.Window = 50_000
		s.Tools[0].Call = func(context.Context, json.RawMessage) ToolResult {
			return ToolResult{Output: strings.Repeat("x", 100_000)}
		}
	})
	if r.res.End != EndNatural || len(m.reqs) != 3 || !summary(m.reqs[1]) {
		t.Fatalf("没有用量也压缩: %+v, %d 次调用", r.res, len(m.reqs))
	}
}
