package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// 续跑时从最近一条摘要起截取历史，摘要之前的 system / developer 指令按原顺序留在摘要前面。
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

// 上下文的大小是最近一条带用量的回复的 input+output 加上之后各条消息的估算；没有带用量的回复时全量估算，连同系统提示与工具定义。
// 图片每张按一份估，知道页数的 PDF 按页估。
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

// 输出上限是模型能力，不是预留：单次请求按窗口的剩余空间收紧，输入多计 15% 也放得下；至少留出自动压缩阈值预留的那一份。
func TestOutputLimitFitsTheRoomLeftInTheWindow(t *testing.T) {
	big := Profile{Window: 1_048_576, MaxOutput: 381_560}
	at := func(p Profile, tokens, override int) Request {
		return Request{Profile: p, MaxOutput: override, Messages: []Message{{Role: "assistant", Meta: &MessageMeta{Usage: Usage{Input: tokens}}}}}
	}
	for _, c := range []struct {
		name string
		req  Request
		want int
	}{
		{"空间充足时用配置的上限", at(big, 100_000, 0), 381_560},
		{"空间不足时收紧到剩余空间", at(big, 722_441, 0), 1_048_576 - 722_441 - 108_366},
		{"到压缩阈值仍留出预留的输出", at(big, autoThreshold(big), 0), maxSummaryOutput},
		{"输入超出窗口时不发 0 或负数，由供应商拒绝后压缩", at(big, 2_000_000, 0), maxSummaryOutput},
		{"单次覆盖的上限更小时用它", at(big, 722_441, 128), 128},
		{"上限等于窗口的模型也放得下输入", at(Profile{Window: 262_144, MaxOutput: 262_144}, 1_000, 0), 262_144 - 1_150},
		{"没有配置上限时照旧省略", at(Profile{Window: 128_000}, 100_000, 0), 0},
		{"窗口未知时不收紧", at(Profile{MaxOutput: 1_000}, 100_000, 0), 1_000},
	} {
		if got := c.req.OutputLimit(); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
	for _, p := range []Profile{big, {Window: 1_000_000, MaxOutput: 384_000}, {Window: 200_000, MaxOutput: 64_000}, {Window: 32_000, MaxOutput: 32_000}} {
		for tokens := 0; tokens < autoThreshold(p); tokens += 997 {
			if out := at(p, tokens, 0).OutputLimit(); out <= 0 || tokens+out > p.Window {
				t.Fatalf("窗口 %d: 压缩之前输入 %d + 输出 %d 应放得下", p.Window, tokens, out)
			}
		}
	}
}

// 没有用量时按整份请求估算，连同系统提示与工具定义。
func TestOutputLimitCountsTheWholeRequest(t *testing.T) {
	req := Request{
		Profile:  Profile{Window: 100_000, MaxOutput: 100_000},
		System:   []string{strings.Repeat("s", 30_000)},
		Tools:    []ToolSpec{{Name: "T", Description: strings.Repeat("d", 29_999)}},
		Messages: []Message{{Role: "user", Parts: []Part{{Type: "text", Text: strings.Repeat("u", 30_000)}}}},
	}
	if got, want := req.OutputLimit(), 100_000-30_000-4_500; got != want {
		t.Fatalf("%d, want %d", got, want)
	}
}

// 严格校验「输入 + 输出不超过窗口」的供应商：上下文过了大半、还没到压缩阈值时，回复与手动压缩的摘要请求都放得下。
func TestAStrictProviderAcceptsRequestsBelowTheThreshold(t *testing.T) {
	const window, used = 1_048_576, 722_441
	m := &script{fn: func(req Request, _ int) (Reply, error) {
		if used+req.OutputLimit() > window {
			return Reply{}, &FailedRequest{Err: errors.New("maximum context length"), Cause: "invalid_request"}
		}
		return say("<summary>s</summary>"), nil
	}}
	var spec Spec
	r := runRound(t, m, func(s *Spec) {
		s.Profile.Window, s.Profile.MaxOutput = window, 381_560
		s.History = append(s.History,
			Message{Role: "assistant", Meta: &MessageMeta{Usage: Usage{Input: used}}, Parts: []Part{{Type: "text", Text: "ok"}}},
			Message{Role: "user", Parts: []Part{{Type: "text", Text: "more"}}})
		spec = *s
	})
	if r.res.End != EndNatural || len(m.reqs) != 1 {
		t.Fatalf("不必压缩, 直接回复: %+v, %d 次调用", r.res, len(m.reqs))
	}
	if err := Compact(context.Background(), spec, ""); err != nil || !summary(m.reqs[1]) {
		t.Fatalf("手动压缩: %v", err)
	}
}

// 一批大的工具结果在发给模型之前就触发压缩：上次的用量加上新结果的估算越过了阈值。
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

// 不报用量的供应商照样会压缩：全量估算越过阈值。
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
