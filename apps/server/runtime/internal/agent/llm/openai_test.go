package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// chunks 是一条覆盖正文/跨分片工具调用/用量的标准流; 第一帧带的 reasoning_content 不是标准字段, 必须被忽略.
var chunks = []string{
	`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"先看看"}}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"content":"结论"}}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"read","arguments":"{\"p\""}}]}}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}}]},"finish_reason":"tool_calls"}]}`,
	`{"id":"c1","object":"chat.completion.chunk","created":1,"model":"m","choices":[],"usage":{"prompt_tokens":100,"completion_tokens":10,"total_tokens":110,"prompt_tokens_details":{"cached_tokens":25},"completion_tokens_details":{"reasoning_tokens":4}}}`,
	`[DONE]`,
}

func TestOpenAIStream(t *testing.T) {
	var body struct {
		Stream        bool `json:"stream"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode request: %v", err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, c := range chunks {
			_, _ = io.WriteString(w, "data: "+c+"\n\n")
		}
	}))
	defer server.Close()

	var text, thinking, toolInput strings.Builder
	provider := newOpenAI(server.URL, "", nil)
	reply, err := provider.stream(context.Background(), loop.Request{
		Profile: loop.Profile{Model: "m", MaxOutput: 1024},
	}, func(ev loop.Event) error {
		switch ev.Kind {
		case "text":
			text.WriteString(ev.Text)
		case "thinking":
			thinking.WriteString(ev.Text)
		case "tool_input":
			if ev.Name != "read" {
				t.Errorf("参数增量的工具名 = %q (名字只在第一个分片里)", ev.Name)
			}
			toolInput.WriteString(ev.Text)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	if !body.Stream || !body.StreamOptions.IncludeUsage {
		t.Errorf("request = %+v", body)
	}
	if text.String() != "结论" || thinking.Len() != 0 || toolInput.String() != `{"p":1}` {
		t.Errorf("deltas: text=%q thinking=%q tool_input=%q", text.String(), thinking.String(), toolInput.String())
	}
	if reply.Usage != (loop.Usage{Input: 100, Output: 10, CacheRead: 25, Reasoning: 4}) {
		t.Errorf("usage = %+v", reply.Usage)
	}
	if reply.Stop != "tool_use" {
		t.Errorf("stop = %s", reply.Stop)
	}
	want := []loop.Part{
		{Type: "text", Text: "结论"},
		{Type: "tool_call", ToolUseID: "t1", Name: "read", Input: json.RawMessage(`{"p":1}`)},
	}
	if len(reply.Parts) != len(want) {
		t.Fatalf("parts = %+v", reply.Parts)
	}
	for i, p := range reply.Parts {
		if p.Type != want[i].Type || p.Text != want[i].Text || p.ToolUseID != want[i].ToolUseID ||
			p.Name != want[i].Name || string(p.Input) != string(want[i].Input) {
			t.Errorf("part[%d] = %+v, want %+v", i, p, want[i])
		}
	}
}

func TestOpenAIMessagesToolResult(t *testing.T) {
	out := openAIMessages([]string{"sys"}, []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Parts: []loop.Part{
			{Type: "tool_call", ToolUseID: "t1", Name: "read", Input: json.RawMessage(`{}`)},
		}},
		{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "t1", Output: "ok"}}},
	})
	if len(out) != 4 {
		t.Fatalf("messages = %d: %+v", len(out), out)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`"role":"system"`, `"role":"user"`, `"role":"assistant"`,
		`"role":"tool"`, `"tool_call_id":"t1"`, `"name":"read"`,
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("missing %s in %s", want, raw)
		}
	}
}

// 同一条 user 消息里既有工具结果又有文字 (附在结果后面的内容, PostToolBatch 追加的上下文): tool 消息紧跟带调用的助手消息,
// 文字在它们之后, 几段合成一条, 段间空一行.
func TestOpenAIPutsToolMessagesBeforeTheUserTextOfTheSameMessage(t *testing.T) {
	out := openAIMessages(nil, []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Parts: []loop.Part{
			{Type: "tool_call", ToolUseID: "t1", Name: "read", Input: json.RawMessage(`{}`)},
			{Type: "tool_call", ToolUseID: "t2", Name: "read", Input: json.RawMessage(`{}`)},
		}},
		{Role: "user", Parts: []loop.Part{
			{Type: "tool_result", ToolUseID: "t1", Output: "one"},
			{Type: "tool_result", ToolUseID: "t2", Output: "two"},
			{Type: "text", Text: "ATTACHED", ToolUseID: "t1"},
			{Type: "text", Text: "EXTRA-CONTEXT"},
		}},
	})
	var roles []string
	for _, m := range out {
		switch {
		case m.OfUser != nil:
			roles = append(roles, "user")
		case m.OfAssistant != nil:
			roles = append(roles, "assistant")
		case m.OfTool != nil:
			roles = append(roles, "tool")
		}
	}
	if got := strings.Join(roles, ","); got != "user,assistant,tool,tool,user" {
		t.Fatalf("工具结果要紧跟调用, 追加的文字在后: %s", got)
	}
	if last := out[len(out)-1]; last.OfUser == nil || last.OfUser.Content.OfString.Value != "ATTACHED\n\nEXTRA-CONTEXT" {
		t.Fatalf("最后一条是附着的内容与追加的上下文: %+v", last)
	}
}

// 测试连接失败时, 服务端给的原因要能出现在错误里; SDK 自己的 Error() 只有状态行.
func TestOpenAIErrorKeepsServerDetail(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"error":{"message":"No auth credentials found","code":401}}`)
	}))
	defer server.Close()

	_, err := ListModels(context.Background(), "openai", server.URL, "bad")
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(err.Error(), "No auth credentials found") {
		t.Errorf("error = %v", err)
	}
}

func TestOpenAICompactionBecomesText(t *testing.T) {
	out := openAIMessages(nil, []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "compaction", Summary: "摘要"}}},
	})
	raw, _ := json.Marshal(out)
	// json.Marshal 会把尖括号转义成 \u003c, 只看标签名与正文.
	if !strings.Contains(string(raw), "This session is being continued from a previous conversation") || !strings.Contains(string(raw), "Summary:\\n摘要") {
		t.Errorf("compaction = %s", raw)
	}
}

// system / developer 指令按原 role 交给 OpenAI, 多段文字合成一条.
func TestOpenAIMessagesKeepInstructionRoles(t *testing.T) {
	out := openAIMessages([]string{"sys"}, []loop.Message{
		{Role: "developer", Parts: []loop.Part{{Type: "text", Text: "a"}, {Type: "text", Text: "b"}}},
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "system", Parts: []loop.Part{{Type: "text", Text: "c"}}},
	})
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"content":"sys","role":"system"},{"content":"a\n\nb","role":"developer"},{"content":"go","role":"user"},{"content":"c","role":"system"}]`
	if string(raw) != want {
		t.Fatalf("got  %s\nwant %s", raw, want)
	}
}
