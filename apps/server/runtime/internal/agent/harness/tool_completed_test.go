package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 工具结果落库时, 订阅了的工具的完成写一条 tool.completed (同一个事务, 只带调用的引用与成功与否, 输出留在历史里); 没订阅的工具与没人订阅时不写.
func TestToolCompletedPersistsOnlySubscribedToolsWithTheResult(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("worker"))
	ctx := context.Background()
	if err := e.h.SubscribeLifecycle([]Subscription{{Kind: ToolCompleted, Tools: []string{"Bash"}}}); err != nil {
		t.Fatal(err)
	}
	root, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 7, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 7, Role: "worker", ParentSessionID: &root.ID, Depth: 1}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	call := loop.Message{Role: "assistant", Parts: []loop.Part{{Type: "tool_call", ToolUseID: "bash-one", Name: "Bash", Input: json.RawMessage(`{"command":"show"}`)}, {Type: "tool_call", ToolUseID: "read-one", Name: "Read", Input: json.RawMessage(`{}`)}}}
	if err := (&unit{h: e.h, id: child.ID}).persistMessage(0, call); err != nil {
		t.Fatal(err)
	}
	result := loop.Message{Role: "user", Parts: []loop.Part{{Type: "tool_result", ToolUseID: "bash-one", Output: "https://lab.test/api", IsError: true}, {Type: "tool_result", ToolUseID: "read-one", Output: "read"}}}
	failure := faults.fail("INSERT INTO agent_events", 1)
	if err := (&unit{h: e.h, id: child.ID}).persistMessage(1, result); err == nil {
		t.Fatal("event failure must roll back output")
	}
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM agent_messages WHERE session_id=$1 AND seq=1`, child.ID).Scan(&n); err != nil || n != 0 || faults.hits(failure) != 1 {
		t.Fatalf("atomic rollback: %d %v", n, err)
	}
	if err := (&unit{h: e.h, id: child.ID}).persistMessage(1, result); err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err := db.QueryRow(`SELECT payload FROM agent_events WHERE session_id=$1 AND kind=$2`, child.ID, ToolCompleted).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var c ToolCompletion
	if err := json.Unmarshal(payload, &c); err != nil {
		t.Fatal(err)
	}
	if c.RootSessionID != root.ID || c.SessionID != child.ID || c.ParentSessionID != root.ID || c.ToolName != "Bash" || c.ToolUseID != "bash-one" || c.Success ||
		strings.Contains(string(payload), "https://") {
		t.Fatalf("a reference to the call only: %s", payload)
	}
	record, err := e.h.ToolCallRecord(ctx, child.ID, c.ToolUseID)
	if err != nil || record.Output != "https://lab.test/api" {
		t.Fatalf("read durable output: %+v %v", record, err)
	}
	var atomic bool
	if err := db.QueryRow(`SELECT m.created_at=e.created_at FROM agent_messages m JOIN agent_events e ON e.session_id=m.session_id WHERE m.session_id=$1 AND m.seq=1 AND e.kind=$2`, child.ID, ToolCompleted).Scan(&atomic); err != nil || !atomic {
		t.Fatalf("same transaction: %v %v", atomic, err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM agent_events WHERE session_id=$1`, child.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("only the subscribed tool, once: %d %v", n, err)
	}
	// 没人订阅时什么也不写 (SessionStart 也不写)
	if err := e.h.SubscribeLifecycle(nil); err != nil {
		t.Fatal(err)
	}
	other, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 7, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&unit{h: e.h, id: other.ID}).persistMessage(0, call); err != nil {
		t.Fatal(err)
	}
	if err := (&unit{h: e.h, id: other.ID}).persistMessage(1, result); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT count(*) FROM agent_events WHERE session_id=$1`, other.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("nothing subscribed, nothing written: %d %v", n, err)
	}
	if err := e.h.SubscribeLifecycle([]Subscription{{Kind: "PreToolUse"}}); err == nil {
		t.Fatal("PreToolUse is not a lifecycle event")
	}
}
