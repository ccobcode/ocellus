package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/openai/openai-go/v3"
)

// 两家适配器的映射写成共用的表: 每行一种输入, 经 RequestBody (同真实调用走适配器与 SDK) 断言两家各自的请求体.

// body 是 req 经适配器写成的请求体, 解成 JSON 对象.
func body(t *testing.T, req loop.Request) map[string]any {
	t.Helper()
	raw, err := RequestBody(context.Background(), req)
	if err != nil {
		t.Fatalf("%s: %v", req.Profile.Format, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: 不是 JSON: %s", req.Profile.Format, raw)
	}
	return out
}

func jsonOf(v any) string {
	if v == nil {
		return ""
	}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// 思考: anthropic 按画像发 (打开发 ThinkingOn, 关掉发 ThinkingOff, 画像里为空或这一轮没有选择时不发); openai 不发 (标准协议没有开关).
func TestThinkingFollowsTheProfile(t *testing.T) {
	adaptiveOnly := loop.Profile{ThinkingOn: "adaptive"}
	disabled := loop.Profile{ThinkingOn: "adaptive", ThinkingOff: "disabled"}
	betweenTools := loop.Profile{ThinkingOn: "adaptive", ThinkingOff: "between_tools"}
	none := loop.Profile{}
	for _, c := range []struct {
		profile  loop.Profile
		thinking string
		want     string
	}{
		{adaptiveOnly, "enabled", `{"type":"adaptive"}`},
		{adaptiveOnly, "disabled", ""},
		{adaptiveOnly, "", ""},
		{disabled, "disabled", `{"type":"disabled"}`},
		{betweenTools, "disabled", `{"type":"between_tools"}`},
		{none, "enabled", ""},
		{none, "disabled", ""},
	} {
		for _, format := range []string{"anthropic", "openai"} {
			p := c.profile
			p.Format, p.Model, p.MaxOutput = format, "m", 1000
			got := body(t, loop.Request{Profile: p, Thinking: c.thinking})
			want := c.want
			if format == "openai" {
				want = ""
			}
			if s := jsonOf(got["thinking"]); s != want {
				t.Errorf("%s %+v thinking=%q: %s, want %s", format, c.profile, c.thinking, s, want)
			}
		}
	}
}

// 停止原因: 两家的每种停止原因对应的 Reply.Stop, 拒绝时连同原因 (Anthropic 的 stop_details, OpenAI 的 message.refusal).
func TestStopReasons(t *testing.T) {
	for _, c := range []struct{ in, stop, refusal string }{
		{`{"stop_reason":"end_turn"}`, loop.StopEnd, ""},
		{`{"stop_reason":"stop_sequence"}`, loop.StopEnd, ""},
		{`{"stop_reason":"pause_turn"}`, loop.StopEnd, ""},
		{`{"stop_reason":"tool_use"}`, loop.StopToolUse, ""},
		{`{"stop_reason":"max_tokens"}`, loop.StopMaxTokens, ""},
		{`{"stop_reason":"model_context_window_exceeded"}`, loop.StopContextWindow, ""},
		{`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"Malware."}}`, loop.StopRefusal, "Malware. (cyber)"},
		{`{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"bio","explanation":null}}`, loop.StopRefusal, "bio"},
		{`{"stop_reason":"refusal","stop_details":null}`, loop.StopRefusal, ""},
	} {
		var msg anthropic.Message
		if err := json.Unmarshal([]byte(c.in), &msg); err != nil {
			t.Fatal(err)
		}
		if stop, refusal := stopAnthropic(msg); stop != c.stop || refusal != c.refusal {
			t.Errorf("anthropic %s: %q %q, want %q %q", c.in, stop, refusal, c.stop, c.refusal)
		}
	}
	for _, c := range []struct{ in, stop, refusal string }{
		{`{"finish_reason":"stop","message":{"role":"assistant","content":"ok"}}`, loop.StopEnd, ""},
		{`{"finish_reason":"tool_calls","message":{"role":"assistant"}}`, loop.StopToolUse, ""},
		{`{"finish_reason":"function_call","message":{"role":"assistant"}}`, loop.StopToolUse, ""},
		{`{"finish_reason":"length","message":{"role":"assistant","content":"cut"}}`, loop.StopMaxTokens, ""},
		{`{"finish_reason":"content_filter","message":{"role":"assistant"}}`, loop.StopRefusal, "content_filter"},
		{`{"finish_reason":"stop","message":{"role":"assistant","refusal":"I can't help with that."}}`, loop.StopRefusal, "I can't help with that."},
	} {
		var choice openai.ChatCompletionChoice
		if err := json.Unmarshal([]byte(c.in), &choice); err != nil {
			t.Fatal(err)
		}
		if stop, refusal := stopOpenAI(choice); stop != c.stop || refusal != c.refusal {
			t.Errorf("openai %s: %q %q, want %q %q", c.in, stop, refusal, c.stop, c.refusal)
		}
	}
}

// sse 回放一串 SSE 事件 (每项是 "event 名|data" 或只有 data), 交给 format 的适配器流一次, 返回回复.
func sse(t *testing.T, format string, events ...string) loop.Reply {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			if name, data, ok := strings.Cut(e, "|"); ok {
				_, _ = io.WriteString(w, "event: "+name+"\ndata: "+data+"\n\n")
			} else {
				_, _ = io.WriteString(w, "data: "+e+"\n\n")
			}
		}
	}))
	defer srv.Close()
	a, err := newAdapter(format, srv.URL, "k", nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := a.stream(context.Background(), loop.Request{Profile: loop.Profile{Format: format, Model: "m", MaxOutput: 100}}, func(loop.Event) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	return reply
}

// anthropicStream 是一条 Anthropic 回复的 SSE 事件: 依次是这些内容块 (content_block_start 的 JSON), 以 stop 停下.
func anthropicStream(stop string, blocks ...string) []string {
	out := []string{`message_start|{"type":"message_start","message":{"id":"m1","type":"message","role":"assistant","model":"m","content":[],"stop_reason":null,"usage":{"input_tokens":1,"output_tokens":1}}}`}
	for i, b := range blocks {
		out = append(out,
			fmt.Sprintf(`content_block_start|{"type":"content_block_start","index":%d,"content_block":%s}`, i, b),
			fmt.Sprintf(`content_block_stop|{"type":"content_block_stop","index":%d}`, i))
	}
	return append(out,
		`message_delta|{"type":"message_delta","delta":{"stop_reason":"`+stop+`"},"usage":{"output_tokens":2}}`,
		`message_stop|{"type":"message_stop"}`)
}

// redacted_thinking 收到时原样记下, 发回时原样写回.
func TestRedactedThinkingRoundTrips(t *testing.T) {
	reply := sse(t, "anthropic", anthropicStream("end_turn",
		`{"type":"redacted_thinking","data":"ENC"}`, `{"type":"text","text":"hi"}`)...)
	if len(reply.Parts) != 2 || reply.Parts[0].Type != "redacted_thinking" || reply.Parts[0].Data != "ENC" {
		t.Fatalf("收到: %+v", reply.Parts)
	}
	got := body(t, loop.Request{Profile: loop.Profile{Format: "anthropic", Model: "m", MaxOutput: 100}, Messages: []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Parts: reply.Parts},
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "more"}}},
	}})
	if s := jsonOf(got["messages"]); !strings.Contains(s, `{"data":"ENC","type":"redacted_thinking"}`) {
		t.Fatalf("发回: %s", s)
	}
}

// 请求的映射: 每行一种输入, 两家各自的请求体.
func TestRequestMapping(t *testing.T) {
	user := func(parts ...loop.Part) loop.Message { return loop.Message{Role: "user", Parts: parts} }
	assistant := func(parts ...loop.Part) loop.Message { return loop.Message{Role: "assistant", Parts: parts} }
	text := func(s string) loop.Part { return loop.Part{Type: "text", Text: s} }
	call := loop.Part{Type: "tool_call", ToolUseID: "c1", Name: "Read", Input: json.RawMessage(`{}`)}
	pdf := loop.Media{Path: "docs/r.pdf", MediaType: "application/pdf", Data: []byte("%PDF")}
	for _, c := range []struct {
		name      string
		req       loop.Request
		anthropic func(map[string]any) bool
		openai    func(map[string]any) bool
	}{
		{"推理强度原样发",
			loop.Request{Effort: "high"},
			func(b map[string]any) bool { return jsonOf(b["output_config"]) == `{"effort":"high"}` },
			func(b map[string]any) bool { return b["reasoning_effort"] == "high" }},
		{"输出上限: anthropic 的 max_tokens, openai 的 max_completion_tokens",
			loop.Request{},
			func(b map[string]any) bool { return b["max_tokens"] == 1000.0 },
			func(b map[string]any) bool { return b["max_completion_tokens"] == 1000.0 && b["max_tokens"] == nil }},
		{"调用方给的更小的输出上限",
			loop.Request{MaxOutput: 128},
			func(b map[string]any) bool { return b["max_tokens"] == 128.0 },
			func(b map[string]any) bool { return b["max_completion_tokens"] == 128.0 }},
		{"工具结果出错: anthropic 的 is_error, openai 包在 <tool_use_error> 里",
			loop.Request{Messages: []loop.Message{user(text("go")), assistant(call), user(loop.Part{Type: "tool_result", ToolUseID: "c1", Output: "boom", IsError: true})}},
			func(b map[string]any) bool { return strings.Contains(jsonOf(b["messages"]), `"is_error":true`) },
			func(b map[string]any) bool {
				return strings.Contains(jsonOf(b["messages"]), `"content":"<tool_use_error>boom</tool_use_error>"`)
			}},
		{"空的助手消息两家都不发",
			loop.Request{Messages: []loop.Message{user(text("a")), assistant(), user(text("b"))}},
			func(b map[string]any) bool { return !strings.Contains(jsonOf(b["messages"]), `"assistant"`) },
			func(b map[string]any) bool { return !strings.Contains(jsonOf(b["messages"]), `"assistant"`) }},
		{"多段文字: anthropic 各自一块, openai 段间空一行",
			loop.Request{Messages: []loop.Message{user(text("go")), assistant(text("a"), text("b")), user(text("c"))}},
			func(b map[string]any) bool {
				return strings.Contains(jsonOf(b["messages"]), `[{"text":"a","type":"text"},{"text":"b","type":"text"}]`)
			},
			func(b map[string]any) bool { return strings.Contains(jsonOf(b["messages"]), `"content":"a\n\nb"`) }},
		{"思考块: anthropic 原样 (历史已按模型过滤), openai 不发",
			loop.Request{Messages: []loop.Message{user(text("go")), assistant(loop.Part{Type: "thinking", Text: "hmm", Signature: "sig"}, text("a")), user(text("c"))}},
			func(b map[string]any) bool { return strings.Contains(jsonOf(b["messages"]), `"signature":"sig"`) },
			func(b map[string]any) bool { return !strings.Contains(jsonOf(b["messages"]), "hmm") }},
		{"PDF: anthropic 的 document, openai 的 file",
			loop.Request{Messages: []loop.Message{user(text("go"), loop.Part{Type: "media", Media: []loop.Media{pdf}})}},
			func(b map[string]any) bool { return strings.Contains(jsonOf(b["messages"]), `"type":"document"`) },
			func(b map[string]any) bool {
				return strings.Contains(jsonOf(b["messages"]), `{"file":{"file_data":"data:application/pdf;base64,JVBERg==","filename":"r.pdf"},"type":"file"}`)
			}},
	} {
		for format, check := range map[string]func(map[string]any) bool{"anthropic": c.anthropic, "openai": c.openai} {
			req := c.req
			req.Profile = loop.Profile{Format: format, Model: "m", MaxOutput: 1000}
			if got := body(t, req); !check(got) {
				t.Errorf("%s: %s: %s", c.name, format, jsonOf(got))
			}
		}
	}
}

// 输出上限: anthropic 的画像总有 (适配器里没有默认值, 没有就报错); openai 为 0 时不发.
func TestOutputLimitIsRequiredOnlyForAnthropic(t *testing.T) {
	if _, err := RequestBody(context.Background(), loop.Request{Profile: loop.Profile{Format: "anthropic", Model: "m"}}); err == nil {
		t.Fatal("anthropic 没有输出上限应报错")
	}
	if b := body(t, loop.Request{Profile: loop.Profile{Format: "openai", Model: "m"}}); b["max_completion_tokens"] != nil || b["max_tokens"] != nil {
		t.Fatalf("openai 为 0 时不发: %s", jsonOf(b))
	}
}

// 回复的映射: 空回复两家都没有片段; anthropic 的多个文字块各是一段, openai 只有一段.
func TestReplyMapping(t *testing.T) {
	if r := sse(t, "anthropic", anthropicStream("end_turn")...); len(r.Parts) != 0 || r.Stop != loop.StopEnd {
		t.Fatalf("anthropic 空回复: %+v", r)
	}
	openAIEmpty := []string{
		`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":"stop"}]}`,
		`[DONE]`,
	}
	if r := sse(t, "openai", openAIEmpty...); len(r.Parts) != 0 || r.Stop != loop.StopEnd {
		t.Fatalf("openai 空回复: %+v", r)
	}
	r := sse(t, "anthropic", anthropicStream("end_turn", `{"type":"text","text":"a"}`, `{"type":"text","text":"b"}`)...)
	if len(r.Parts) != 2 || r.Parts[0].Text != "a" || r.Parts[1].Text != "b" {
		t.Fatalf("anthropic 多段文字: %+v", r.Parts)
	}
	r = sse(t, "openai",
		`{"id":"c","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","refusal":"no"},"finish_reason":"stop"}]}`,
		`[DONE]`)
	if r.Stop != loop.StopRefusal || r.Refusal != "no" {
		t.Fatalf("openai 流里的 refusal: %+v", r)
	}
}
