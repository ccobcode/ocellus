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

func TestAnthropicMessagesPreserveToolAndThinking(t *testing.T) {
	msgs := []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Parts: []loop.Part{
			{Type: "thinking", Text: "想", Signature: "sig"},
			{Type: "tool_call", ToolUseID: "t1", Name: "read", Input: json.RawMessage(`{"a":1}`)},
		}},
		{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "t1", Output: "ok"}}},
	}
	out := anthropicMessages(msgs)
	if len(out) != 3 {
		t.Fatalf("messages = %d", len(out))
	}
	raw, _ := json.Marshal(out[1])
	if string(raw) == "" ||
		!strings.Contains(string(raw), `"type":"thinking"`) ||
		!strings.Contains(string(raw), `"tool_use"`) ||
		!strings.Contains(string(raw), `"a":1`) {
		t.Fatalf("assistant blocks = %s", raw)
	}
	raw, _ = json.Marshal(out[2])
	if !strings.Contains(string(raw), `"tool_result"`) || !strings.Contains(string(raw), `"t1"`) {
		t.Fatalf("tool result = %s", raw)
	}
}

// 历史只在最后一条消息的最后一块上打缓存断点; 那一块是思考块 (带不了断点) 时打在它前面最近的一块上.
func TestAnthropicHistoryCacheBreakpointOnTheLastBlock(t *testing.T) {
	msgs := []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "assistant", Parts: []loop.Part{{Type: "tool_call", ToolUseID: "t1", Name: "read", Input: json.RawMessage(`{}`)}}},
		{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "t1", Output: "a"}, {Type: "text", Text: "b"}}},
	}
	raw, _ := json.Marshal(anthropicMessages(msgs))
	if n := strings.Count(string(raw), `"cache_control"`); n != 1 || !strings.Contains(string(raw), `"text":"b","cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("断点只在最后一块上: %s", raw)
	}

	msgs = append(msgs, loop.Message{Role: "assistant", Parts: []loop.Part{
		{Type: "text", Text: "c"}, {Type: "thinking", Text: "想", Signature: "sig"},
	}})
	raw, _ = json.Marshal(anthropicMessages(msgs))
	if n := strings.Count(string(raw), `"cache_control"`); n != 1 || !strings.Contains(string(raw), `"text":"c","cache_control":{"type":"ephemeral"}`) {
		t.Fatalf("最后是思考块时往前挪一块: %s", raw)
	}
}

// 图片与 PDF: Anthropic 用户消息里是 image / document 块, 工具结果里的图片放在结果块里; 没有内容的换成说明文字.
func TestAnthropicMedia(t *testing.T) {
	msgs := []loop.Message{
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "看图"}, {Type: "media", Media: []loop.Media{
			{Path: "a.png", MediaType: "image/png", Data: []byte("PNGDATA")},
			{Path: "b.pdf", MediaType: "application/pdf", Data: []byte("PDFDATA")},
			{Path: "c.png", MediaType: "image/png", Note: "读不到"},
		}}}},
		{Role: "assistant", Parts: []loop.Part{{Type: "tool_call", ToolUseID: "t1", Name: "Read", Input: json.RawMessage(`{}`)}}},
		{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "t1", Output: "a.png", Media: []loop.Media{{Path: "a.png", MediaType: "image/png", Data: []byte("PNGDATA")}}}}},
	}
	raw, _ := json.Marshal(anthropicMessages(msgs))
	s := string(raw)
	for _, want := range []string{`"type":"image"`, `"media_type":"image/png"`, `"type":"document"`, `"media_type":"application/pdf"`, `[image c.png: 读不到]`} {
		if !strings.Contains(s, want) {
			t.Errorf("缺 %s: %s", want, s)
		}
	}
	if !strings.Contains(s, `"tool_use_id":"t1"`) || strings.Count(s, `"type":"image"`) != 2 {
		t.Errorf("工具结果里带图片: %s", s)
	}
}

// OpenAI: 图片是 data URL 的 image_url; tool 消息只能是文字, 结果附带的图片挪到随后的 user 消息里.
func TestOpenAIMedia(t *testing.T) {
	msgs := []loop.Message{
		{Role: "assistant", Parts: []loop.Part{{Type: "tool_call", ToolUseID: "t1", Name: "Read", Input: json.RawMessage(`{}`)}}},
		{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "t1", Output: "a.png", Media: []loop.Media{{Path: "a.png", MediaType: "image/png", Data: []byte("PNG")}}}}},
	}
	out := openAIMessages(nil, msgs)
	if len(out) != 3 {
		t.Fatalf("助手, tool, 带图片的 user: %d", len(out))
	}
	raw, _ := json.Marshal(out[2])
	if !strings.Contains(string(raw), `data:image/png;base64,`) || !strings.Contains(string(raw), "attached to the result of call t1") {
		t.Fatalf("图片挪到 user 消息: %s", raw)
	}
}

// 失败现场里内嵌的图片内容换成占位.
func TestStripMedia(t *testing.T) {
	data := strings.Repeat("A", 400)
	body := []byte(`{"messages":[{"source":{"type":"base64","data":"` + data + `"}},{"image_url":{"url":"data:image/png;base64,` + data + `"}},` +
		`{"file":{"file_data":"data:application/pdf;base64,` + data + `","filename":"r.pdf"}}]}`)
	got := string(stripMedia(body))
	if strings.Contains(got, data) || strings.Count(got, "(omitted)") != 3 {
		t.Fatalf("内嵌内容应省略: %s", got)
	}
}

// system / developer 指令以消息的 system role 交给 Anthropic (它没有 developer, 两者是同一级的指令), 不并进 user.
func TestAnthropicMessagesKeepInstructionRoles(t *testing.T) {
	out := anthropicMessages([]loop.Message{
		{Role: "system", Parts: []loop.Part{{Type: "text", Text: "范围"}}},
		{Role: "user", Parts: []loop.Part{{Type: "text", Text: "go"}}},
		{Role: "developer", Parts: []loop.Part{{Type: "text", Text: "格式"}}},
	})
	if len(out) != 3 || out[0].Role != "system" || out[1].Role != "user" || out[2].Role != "system" {
		t.Fatalf("roles = %+v", out)
	}
}

// 从 Anthropic 导入模型时带上 Models API 给的画像: 窗口, 输出上限, 图片与 PDF, 思考的开与关; 第三方供应商没给的项不填.
func TestAnthropicModelsCarryTheProfile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[
			{"id":"claude-a","display_name":"A","max_input_tokens":1000000,"max_tokens":128000,"capabilities":{
				"image_input":{"supported":true},"pdf_input":{"supported":true},
				"thinking":{"supported":true,"types":{"adaptive":{"supported":true},"disabled":{"supported":false},"between_tools":{"supported":true},"enabled":{"supported":false}}}}},
			{"id":"claude-h","display_name":"H","max_input_tokens":200000,"max_tokens":64000,"capabilities":{
				"image_input":{"supported":true},"pdf_input":{"supported":false},
				"thinking":{"supported":true,"types":{"adaptive":{"supported":false},"disabled":{"supported":true},"between_tools":{"supported":false},"enabled":{"supported":true}}}}},
			{"id":"plain","display_name":"plain"}],"has_more":false}`)
	}))
	defer srv.Close()
	models, err := ListModels(context.Background(), "anthropic", srv.URL, "k")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(models)
	want := `[{"id":"claude-a","name":"A","context_window":1000000,"max_tokens":128000,"images":true,"pdf":true,"thinking_on":"adaptive","thinking_off":"between_tools"},` +
		`{"id":"claude-h","name":"H","context_window":200000,"max_tokens":64000,"images":true,"pdf":false,"thinking_on":"","thinking_off":"disabled"},` +
		`{"id":"plain"}]`
	if string(raw) != want {
		t.Fatalf("models = %s\nwant     %s", raw, want)
	}
}
