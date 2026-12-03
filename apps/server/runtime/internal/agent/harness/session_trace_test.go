package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

func TestSessionTraceReadsStoredMessagesInPagesWithinTheWorkspace(t *testing.T) {
	ctx := context.Background()
	reader := mkRole("sender", "SessionTrace")
	var target int64
	model := callOnce("SessionTrace", func() string {
		return fmt.Sprintf(`{"session_id":"%d","offset":1,"limit":1}`, target)
	})
	e, _ := newEnvFull(t, openDB(t), model, Config{MaxToolOutput: 2000}, nil, reader)
	create := func(workspace int64) *session.Session {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: workspace, Role: reader.Name})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	peer, other, caller := create(1), create(2), create(1)
	target = peer.ID
	for _, m := range []struct {
		seq, workspace int
		role           string
		part           loop.Part
	}{
		{1, 1, "user", loop.Part{Type: "text", Text: "first input"}},
		{4, 1, "assistant", loop.Part{Type: "tool_call", Name: "Read", ToolUseID: "read", Input: json.RawMessage(`{"path":"note.txt"}`)}},
		{5, 1, "user", loop.Part{Type: "tool_result", ToolUseID: "read", Output: strings.Repeat("long output\n", 900)}},
		{7, 1, "assistant", loop.Part{Type: "text", Text: "final answer"}},
		{0, 2, "user", loop.Part{Type: "text", Text: "another workspace"}},
	} {
		id := peer.ID
		if m.workspace == 2 {
			id = other.ID
		}
		parts, _ := json.Marshal([]loop.Part{m.part})
		if err := e.st.AppendMessage(ctx, &session.Message{SessionID: id, Seq: m.seq, Role: m.role, Parts: parts}); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.h.Send(ctx, caller.ID, SendParams{Text: "read the trace"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, caller.ID, 1)
	readPage := func(output string) sessionTracePage {
		t.Helper()
		var page sessionTracePage
		if err := json.Unmarshal([]byte(output), &page); err != nil {
			t.Fatalf("invalid trace page: %v: %s", err, output)
		}
		return page
	}
	if page := readPage(toolOutput(t, e, caller.ID)); page.SessionID != peer.ID || page.Offset != 1 ||
		page.NextOffset == nil || *page.NextOffset != 2 || len(page.Messages) != 1 ||
		!strings.Contains(string(page.Messages[0]), `"seq":4`) || !strings.Contains(string(page.Messages[0]), `"type":"tool_call"`) {
		t.Fatalf("expected one tool call and the next offset, got %+v", page)
	}
	env := &sessionEnv{h: e.h, s: caller, r: reader}
	for _, offset := range []int{2, 3, 4} {
		out := sessionTraceDef().Call(ctx, env, json.RawMessage(fmt.Sprintf(`{"session_id":"%d","offset":%d}`, peer.ID, offset)))
		page := readPage(out.Output)
		switch offset {
		case 2:
			if page.NextOffset == nil || *page.NextOffset != 3 || len(page.Messages) != 1 || !strings.Contains(string(page.Messages[0]), `"parts_preview"`) {
				t.Fatalf("large message should return a preview and advance the offset: %s", out.Output)
			}
		case 3:
			if page.NextOffset != nil || len(page.Messages) != 1 || !strings.Contains(string(page.Messages[0]), "final answer") {
				t.Fatalf("expected the last page: %s", out.Output)
			}
		case 4:
			if page.NextOffset != nil || page.Messages == nil || len(page.Messages) != 0 {
				t.Fatalf("expected an empty page: %s", out.Output)
			}
		}
	}
	if out := sessionTraceDef().Call(ctx, env, json.RawMessage(`{}`)); out.IsError || readPage(out.Output).SessionID != caller.ID {
		t.Fatalf("omitting session_id should read the current session: %s", out.Output)
	}
	if out := sessionTraceDef().Call(ctx, env, json.RawMessage(fmt.Sprintf(`{"session_id":"%d"}`, other.ID))); !out.IsError || strings.Contains(out.Output, "another workspace") {
		t.Fatalf("a session of another workspace should be rejected: %s", out.Output)
	}
	// offset 与 limit 的范围由 schema 管, loop 在执行之前按它校验.
	schema, err := loop.CompileInputSchema(sessionTraceDef().Schema)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"offset":-1}`, `{"limit":0}`, `{"limit":101}`} {
		if err := schema.Check(json.RawMessage(raw)); err == nil {
			t.Fatalf("expected the input to break the schema: %s", raw)
		}
	}
	if err := schema.Check(json.RawMessage(`{"session_id":"#7","offset":3,"limit":100}`)); err != nil {
		t.Fatalf("a valid input: %v", err)
	}
}
