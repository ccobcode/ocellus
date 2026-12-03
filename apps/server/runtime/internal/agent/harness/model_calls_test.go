package harness

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
)

// 配置没变时, 按现状重建的请求就是模型当时收到的那份: 同一轮里接着工具结果的调用, 下一轮的调用, 一项一项对得上; 一次回复里的两个工具调用是同一项.
func TestModelRequestRebuildsWhatTheModelReceived(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var sent []loop.Request
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		defer mu.Unlock()
		sent = append(sent, req)
		if len(sent) == 1 {
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "a", Name: "Read", Input: json.RawMessage(`{"path":"x"}`)},
				{Type: "tool_call", ToolUseID: "b", Name: "Read", Input: json.RawMessage(`{"path":"y"}`)},
			}}, nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat", "Read"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "one"})
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "two"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)

	calls, err := e.h.ModelCalls(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 3 || !slices.Equal(calls[2].Tools, []string{"Read", "Read"}) || calls[0].Seq <= calls[1].Seq {
		t.Fatalf("三次调用, 新的在前, 两个工具调用算第一次: %+v", calls)
	}
	for i, c := range calls {
		got, err := e.h.ModelRequest(ctx, s.ID, c.Seq)
		if err != nil {
			t.Fatal(err)
		}
		if want := sent[len(sent)-1-i]; canonRequest(t, got) != canonRequest(t, want) {
			t.Errorf("第 %d 次调用:\n重建 %s\n收到 %s", len(sent)-i, canonRequest(t, got), canonRequest(t, want))
		}
	}
	if _, err := e.h.ModelRequest(ctx, s.ID, 0); err != ErrNotFound {
		t.Fatalf("人的输入不是模型调用: %v", err)
	}
}

// canonRequest 把请求写成可比较的文本: 工具入参按 JSON 的值比 (空白与键序不论), 消息的展示元信息不比.
func canonRequest(t *testing.T, req loop.Request) string {
	t.Helper()
	req.Messages = slices.Clone(req.Messages)
	for i := range req.Messages {
		req.Messages[i].Meta = nil
		parts := slices.Clone(req.Messages[i].Parts)
		for j := range parts {
			if len(parts[j].Input) > 0 {
				var v any
				if err := json.Unmarshal(parts[j].Input, &v); err != nil {
					t.Fatal(err)
				}
				parts[j].Input, _ = json.Marshal(v)
			}
		}
		req.Messages[i].Parts = parts
	}
	out, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}
