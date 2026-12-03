package llm

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 请求体走真实调用的适配器与 SDK, 截在传输层: 字段齐全 (含 SDK 自己加的 stream), 地址连不上也拿得到, 不发出去.
func TestRequestBodyIsWhatTheSDKWouldSend(t *testing.T) {
	req := loop.Request{
		System:   []string{"sys"},
		Messages: []loop.Message{{Role: "user", Parts: []loop.Part{{Type: "text", Text: "1+1?"}}}},
		Tools:    []loop.ToolSpec{{Name: "Read", Description: "read", Schema: json.RawMessage(`{"type":"object"}`)}},
	}
	for _, format := range []string{"anthropic", "openai"} {
		req.Profile = loop.Profile{Format: format, Model: "m", MaxOutput: 128}
		body, err := RequestBody(context.Background(), req)
		if err != nil {
			t.Fatalf("%s: %v", format, err)
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(body, &top); err != nil {
			t.Fatalf("%s: 不是 JSON: %s", format, body)
		}
		for _, k := range []string{"model", "messages", "tools", "stream"} {
			if _, ok := top[k]; !ok {
				t.Errorf("%s: 缺 %s: %s", format, k, body)
			}
		}
	}
}
