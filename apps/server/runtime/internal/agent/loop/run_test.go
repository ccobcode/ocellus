package loop

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// 一轮的测试替身：按脚本回复的模型，放行一切的 hook，记在内存里的落库。

// script 是按脚本回复的模型：第 n 次调用（从 0 数）由 fn 决定，请求都记下来。
type script struct {
	mu   sync.Mutex
	reqs []Request
	fn   func(req Request, n int) (Reply, error)
}

func (s *script) Stream(_ context.Context, req Request, _ func(Event) error) (Reply, error) {
	s.mu.Lock()
	n := len(s.reqs)
	s.reqs = append(s.reqs, req)
	s.mu.Unlock()
	return s.fn(req, n)
}

type allowHooks struct{ preCompact string }

func (allowHooks) PreToolUse(context.Context, ToolCall) ToolHookDecision {
	return ToolHookDecision{Decision: DecisionAllow}
}
func (allowHooks) PostToolUse(context.Context, ToolCall, ToolResult) ToolHookOutcome {
	return ToolHookOutcome{}
}
func (allowHooks) PostToolBatch(context.Context, []BatchCall) BatchHookOutcome {
	return BatchHookOutcome{}
}
func (h allowHooks) PreCompact(context.Context) string { return h.preCompact }
func (allowHooks) PostCompact(context.Context, string) {}

// round 是一轮的现场：落库的消息（含压缩摘要）与结果。
type round struct {
	saved []Message
	res   Result
}

// runRound 跑一轮：历史只有一条 "go"，有一个回 "ran <入参>" 的工具 Echo。edit 可以改 spec。
func runRound(t *testing.T, m Provider, edit func(*Spec)) *round {
	t.Helper()
	return runRoundCtx(t, context.Background(), m, edit)
}

// runRoundCtx 同 runRound，这一轮跑在 ctx 上（stop 与超时取消它）。
func runRoundCtx(t *testing.T, ctx context.Context, m Provider, edit func(*Spec)) *round {
	t.Helper()
	r := &round{}
	save := func(_ int, msg Message) error {
		r.saved = append(r.saved, msg)
		return nil
	}
	spec := Spec{
		Provider: m, Profile: Profile{Model: "m", Window: 200_000, MaxOutput: 8_000},
		History: []Message{{Role: "user", Parts: []Part{{Type: "text", Text: "go"}}}},
		Tools: []Tool{{Name: "Echo", Schema: json.RawMessage(`{"type":"object"}`), Call: func(_ context.Context, in json.RawMessage) ToolResult {
			return ToolResult{Output: "ran " + string(in)}
		}}},
		MaxTurns: 20, MaxToolOutput: 100_000,
		Limits: Limits{DefaultToolTimeout: time.Second, MaxToolTimeout: time.Second},
		Hooks:  allowHooks{}, StopRequested: func() bool { return false },
		OnEnd:     func(context.Context, End) []Part { return nil },
		StartSeq:  1,
		OnMessage: save, OnCompact: save,
		AfterCompact: func() []Part { return nil },
		OnUsage:      func(string, Usage) {},
		OnTextDelta:  func(string) {}, OnThinkingDelta: func(string) {},
	}
	if edit != nil {
		edit(&spec)
	}
	r.res = Run(ctx, spec)
	return r
}

// summary 认出压缩的摘要请求。
func summary(req Request) bool {
	last := req.Messages[len(req.Messages)-1]
	return len(last.Parts) == 1 && strings.HasPrefix(last.Parts[0].Text, "Pause the current task and compact")
}

func say(text string) Reply {
	return Reply{Stop: StopEnd, Parts: []Part{{Type: "text", Text: text}}}
}

func callEcho(id, input string) Part {
	return Part{Type: "tool_call", ToolUseID: id, Name: "Echo", Input: json.RawMessage(input)}
}

// shape 把落库的消息写成一行一条：role[kind]：各片段（文字，调用的入参，结果，摘要）。
func shape(msgs []Message) string {
	var lines []string
	for _, m := range msgs {
		var parts []string
		for _, p := range m.Parts {
			switch p.Type {
			case "text", "thinking":
				parts = append(parts, p.Type+"="+p.Text)
			case "tool_call":
				parts = append(parts, "call="+string(p.Input))
			case "tool_result":
				parts = append(parts, "result="+p.Output)
			case "compaction":
				parts = append(parts, "compaction="+p.Summary)
			}
		}
		head := m.Role
		if m.Kind != "" {
			head += "[" + m.Kind + "]"
		}
		lines = append(lines, head+": "+strings.Join(parts, " | "))
	}
	return strings.Join(lines, "\n")
}

// 回复被输出上限截断：截在工具调用中间的那个调用不要，前面完整的调用照常执行，再追加 Claude Code 的续写提示接着跑。
func TestMaxTokensDropsTheCutCallAndContinues(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		if n == 0 {
			return Reply{Stop: StopMaxTokens, Parts: []Part{
				{Type: "text", Text: "writing"}, callEcho("a", `{"x":1}`), callEcho("b", `{"x":`),
			}}, nil
		}
		return say("done"), nil
	}}
	r := runRound(t, m, nil)
	if r.res.End != EndNatural {
		t.Fatalf("接着跑到自然结束: %+v", r.res)
	}
	want := "assistant: text=writing | call={\"x\":1}\nuser: result=ran {\"x\":1}\nuser[synthetic]: text=" + outputLimitInToolCall + "\nassistant: text=done"
	if got := shape(r.saved); got != want {
		t.Fatalf("落库:\n%s\nwant\n%s", got, want)
	}
	if last := m.reqs[1].Messages[len(m.reqs[1].Messages)-1]; last.Parts[0].Text != outputLimitInToolCall {
		t.Fatalf("下一次请求末尾是续写提示: %+v", last)
	}
}

// 只有思考就被截断的回复不落库，提示换成思考那一句；正文被截断的用接着写的那一句。连着截断超过三次才按 api_error 结束。
func TestMaxTokensNudgesByWhereTheCutFellAndGivesUpAfterThree(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		if n == 0 {
			return Reply{Stop: StopMaxTokens, Parts: []Part{{Type: "thinking", Text: "hmm", Signature: "s"}}}, nil
		}
		return Reply{Stop: StopMaxTokens, Parts: []Part{{Type: "text", Text: "long"}}}, nil
	}}
	r := runRound(t, m, nil)
	if r.res.End != EndAPIError || !errors.Is(r.res.Err, ErrMaxOutputTokens) || len(m.reqs) != 4 {
		t.Fatalf("续写三次之后按 api_error 结束: %+v, 调用 %d 次", r.res, len(m.reqs))
	}
	want := strings.Join([]string{
		"user[synthetic]: text=" + outputLimitWhileThinking,
		"assistant: text=long", "user[synthetic]: text=" + outputLimitResume,
		"assistant: text=long", "user[synthetic]: text=" + outputLimitResume,
		"assistant: text=long",
	}, "\n")
	if got := shape(r.saved); got != want {
		t.Fatalf("落库:\n%s\nwant\n%s", got, want)
	}
}

// 正常的回复把截断的次数清零：截断与正常的回复交替时不会因为累计次数结束。
func TestANormalReplyResetsTheTruncationCount(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		switch {
		case n >= 10:
			return say("done"), nil
		case n%2 == 0:
			return Reply{Stop: StopMaxTokens, Parts: []Part{{Type: "text", Text: "cut"}}}, nil
		}
		return Reply{Stop: StopToolUse, Parts: []Part{callEcho("c", `{}`)}}, nil
	}}
	if r := runRound(t, m, nil); r.res.End != EndNatural {
		t.Fatalf("交替时照常结束: %+v", r.res)
	}
}

// 请求本身超窗（prompt is too long）时立即压缩一次再接着跑；压缩之后又超窗而中间没有正常的回复，按 api_error 结束。
func TestAPromptTooLongCompactsOnceAndThenGivesUp(t *testing.T) {
	tooLong := &FailedRequest{Err: errors.New("prompt is too long"), Cause: StopContextWindow}
	for _, again := range []bool{false, true} {
		m := &script{fn: func(req Request, n int) (Reply, error) {
			switch {
			case summary(req):
				return say("<summary>earlier</summary>"), nil
			case n == 0 || again:
				return Reply{}, tooLong
			}
			return say("done"), nil
		}}
		r := runRound(t, m, nil)
		compactions := strings.Count(shape(r.saved), "compaction=earlier")
		if !again && (r.res.End != EndNatural || compactions != 1 || !strings.HasSuffix(shape(r.saved), "assistant: text=done")) {
			t.Fatalf("压缩一次接着跑: %+v\n%s", r.res, shape(r.saved))
		}
		if again && (r.res.End != EndAPIError || !errors.Is(r.res.Err, tooLong.Err) || compactions != 1) {
			t.Fatalf("又超窗按 api_error 结束: %+v\n%s", r.res, shape(r.saved))
		}
	}
}

// 回复因窗口满停下：产出的内容落库，其中的调用不执行（截在中间的那个不要），压缩一次接着跑。PreCompact 阻止时按 api_error 结束。
func TestAFullWindowKeepsTheReplyAndCompacts(t *testing.T) {
	m := &script{fn: func(req Request, n int) (Reply, error) {
		switch {
		case summary(req):
			return say("<summary>earlier</summary>"), nil
		case n == 0:
			return Reply{Stop: StopContextWindow, Parts: []Part{{Type: "text", Text: "half"}, callEcho("a", `{}`), callEcho("b", `{`)}}, nil
		}
		return say("done"), nil
	}}
	r := runRound(t, m, nil)
	want := "assistant: text=half | call={}\nuser: result=The context window was full; the tool was not run.\nuser: compaction=earlier\nassistant: text=done"
	if got := shape(r.saved); r.res.End != EndNatural || got != want {
		t.Fatalf("%+v\n%s\nwant\n%s", r.res, got, want)
	}

	m = &script{fn: func(Request, int) (Reply, error) {
		return Reply{Stop: StopContextWindow, Parts: []Part{{Type: "text", Text: "half"}}}, nil
	}}
	r = runRound(t, m, func(s *Spec) { s.Hooks = allowHooks{preCompact: "no"} })
	if r.res.End != EndAPIError || !strings.Contains(r.res.Err.Error(), "compaction blocked by a hook: no") {
		t.Fatalf("PreCompact 阻止时按 api_error 结束: %+v", r.res)
	}
}

// 拒绝：已产出的内容落库，调用不执行（补错误结果），按 api_error 结束，错误里带着拒绝的原因。
func TestARefusalKeepsWhatWasProducedAndCarriesTheReason(t *testing.T) {
	m := &script{fn: func(Request, int) (Reply, error) {
		return Reply{Stop: StopRefusal, Refusal: "Malware. (cyber)", Parts: []Part{{Type: "text", Text: "Let me"}, callEcho("a", `{}`)}}, nil
	}}
	r := runRound(t, m, nil)
	want := "assistant: text=Let me | call={}\nuser: result=The response was refused; the tool was not run."
	if got := shape(r.saved); r.res.End != EndAPIError || got != want || r.res.Err.Error() != "the model refused the request: Malware. (cyber)" {
		t.Fatalf("%+v\n%s", r.res, got)
	}
}

// 摘要请求自己超窗：再试一次，这次图片与 PDF 换成说明，工具结果截短，输出只要预留的那一份。
func TestASummaryRequestThatOverflowsIsRetriedShrunk(t *testing.T) {
	big := strings.Repeat("x", 5000)
	var shrunk Request
	m := &script{fn: func(req Request, n int) (Reply, error) {
		switch {
		case n == 0:
			return Reply{Stop: StopToolUse, Parts: []Part{callEcho("a", `{}`)}}, nil
		case n == 1:
			return Reply{}, &FailedRequest{Err: errors.New("prompt is too long"), Cause: StopContextWindow}
		case n == 2:
			return Reply{}, &FailedRequest{Err: errors.New("prompt is too long"), Cause: StopContextWindow}
		case n == 3:
			shrunk = req
			return say("<summary>s</summary>"), nil
		}
		return say("done"), nil
	}}
	r := runRound(t, m, func(s *Spec) {
		s.Tools[0].Call = func(context.Context, json.RawMessage) ToolResult {
			return ToolResult{Output: big, Media: []Media{{Path: "a.png", MediaType: "image/png"}}}
		}
		s.Profile.Images, s.Profile.MaxOutput = true, 64_000
		s.LoadMedia = func(Media) ([]byte, error) { return []byte("PNG"), nil }
	})
	if first, retry := m.reqs[2].OutputLimit(), shrunk.OutputLimit(); first != 64_000 || retry != maxSummaryOutput {
		t.Fatalf("输出上限: 第一次 %d, 重试 %d", first, retry)
	}
	if r.res.End != EndNatural || !summary(m.reqs[2]) || !summary(shrunk) {
		t.Fatalf("%+v, %d 次调用", r.res, len(m.reqs))
	}
	if res := m.reqs[2].Messages[2].Parts[0]; len(res.Output) != len(big) || res.Media[0].Data == nil {
		t.Fatalf("第一次摘要请求原样: %d, %+v", len(res.Output), res.Media)
	}
	if res := shrunk.Messages[2].Parts[0]; len(res.Output) >= len(big) || res.Media[0].Data != nil || res.Media[0].Note == "" {
		t.Fatalf("重试时截短结果, 图片换成说明: %d, %+v", len(res.Output), res.Media)
	}
}

// orderHooks 记下 PreToolUse 触发时看到的工具调用次数，按调用记下补的上下文，可以要求停止 loop。
type orderHooks struct {
	allowHooks
	ran    *int
	seen   []int
	stopAt string
}

func (h *orderHooks) PreToolUse(_ context.Context, c ToolCall) ToolHookDecision {
	h.seen = append(h.seen, *h.ran)
	d := ToolHookDecision{Decision: DecisionAllow, Context: "pre-" + string(c.Input)}
	if string(c.Input) == h.stopAt {
		d.Stop = "enough"
	}
	return d
}

// PreToolUse 在每个调用执行之前触发（同 Claude Code）：串行的第二个调用的 PreToolUse 看得到第一个调用的副作用；补的上下文接在结果后面。
func TestPreToolUseFiresRightBeforeEachCall(t *testing.T) {
	ran := 0
	hooks := &orderHooks{ran: &ran}
	m := &script{fn: func(_ Request, n int) (Reply, error) {
		if n == 0 {
			return Reply{Stop: "tool_use", Parts: []Part{{Type: "tool_call", ToolUseID: "a", Name: "Echo", Input: json.RawMessage(`{"n":1}`)}, {Type: "tool_call", ToolUseID: "b", Name: "Echo", Input: json.RawMessage(`{"n":2}`)}}}, nil
		}
		return Reply{Stop: "end_turn", Parts: []Part{{Type: "text", Text: "done"}}}, nil
	}}
	r := runRound(t, m, func(s *Spec) {
		s.Hooks = hooks
		call := s.Tools[0].Call
		s.Tools[0].Call = func(ctx context.Context, in json.RawMessage) ToolResult { ran++; return call(ctx, in) }
	})
	if r.res.End != EndNatural || len(hooks.seen) != 2 || hooks.seen[0] != 0 || hooks.seen[1] != 1 {
		t.Fatalf("the second PreToolUse sees the first call's effect: %v, %+v", hooks.seen, r.res)
	}
	var outs []string
	for _, p := range r.saved[1].Parts {
		outs = append(outs, p.Output)
	}
	if strings.Join(outs, "|") != `ran {"n":1}`+"\n\n"+`pre-{"n":1}|ran {"n":2}`+"\n\n"+`pre-{"n":2}` {
		t.Fatalf("PreToolUse context follows each result: %q", outs)
	}
}

// cancelHooks 在 PreToolUse 里取消这一轮（stop 落在 hook 期间），照样放行。
type cancelHooks struct {
	allowHooks
	cancel context.CancelCauseFunc
}

func (h cancelHooks) PreToolUse(context.Context, ToolCall) ToolHookDecision {
	h.cancel(ErrStop)
	return ToolHookDecision{Decision: DecisionAllow}
}

// stop 落在 PreToolUse 期间：hook 放行了，工具也不开跑，这次调用记为已中断。
func TestAStopDuringPreToolUseKeepsTheToolFromRunning(t *testing.T) {
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	ran := 0
	m := &script{fn: func(Request, int) (Reply, error) {
		return Reply{Stop: "tool_use", Parts: []Part{callEcho("a", `{"n":1}`)}}, nil
	}}
	r := runRoundCtx(t, ctx, m, func(s *Spec) {
		s.Hooks = cancelHooks{cancel: cancel}
		s.Tools[0].Call = func(context.Context, json.RawMessage) ToolResult { ran++; return ToolResult{Output: "ran"} }
	})
	if ran != 0 || r.res.End != EndStop {
		t.Fatalf("the tool does not run and the round ends as stop: ran %d, %+v", ran, r.res)
	}
	if out := r.saved[1].Parts[0]; !out.IsError || out.Output != interruptedText {
		t.Fatalf("the call is recorded as interrupted: %+v", out)
	}
}

// PreToolUse 要求停止 loop（continue:false）：这次调用不执行，这一批结束之后这一轮以 hook_stop 结束。
func TestPreToolUseCanStopTheRound(t *testing.T) {
	ran := 0
	hooks := &orderHooks{ran: &ran, stopAt: `{"n":2}`}
	m := &script{fn: func(_ Request, n int) (Reply, error) {
		return Reply{Stop: "tool_use", Parts: []Part{{Type: "tool_call", ToolUseID: "a", Name: "Echo", Input: json.RawMessage(`{"n":1}`)}, {Type: "tool_call", ToolUseID: "b", Name: "Echo", Input: json.RawMessage(`{"n":2}`)}}}, nil
	}}
	r := runRound(t, m, func(s *Spec) {
		s.Hooks = hooks
		call := s.Tools[0].Call
		s.Tools[0].Call = func(ctx context.Context, in json.RawMessage) ToolResult { ran++; return call(ctx, in) }
	})
	if r.res.End != EndHookStop || ran != 1 || len(m.reqs) != 1 {
		t.Fatalf("the round ends as hook_stop after the batch, b does not run: %+v, ran %d, %d model calls", r.res, ran, len(m.reqs))
	}
	if out := r.saved[1].Parts[1]; !out.IsError || !strings.Contains(out.Output, "enough") {
		t.Fatalf("b's result says a hook stopped the round: %+v", out)
	}
}
