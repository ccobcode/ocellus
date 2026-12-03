package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 会话历史里的工具调用记录: 结果与它之前最近的同 id 调用配对 (一条消息里几个结果按位置排, 重复的 id 各配各的), 连同子会话按结果写入的时间排列;
// 结局来自调用记录 (按会话与 tool_use_id 对上, 对不上为空串); 找不到调用的结果照样列出 (tool 为空). 按 cursor 的位置翻页; 按 id 读最近的一次, 只在这个会话里找.
func TestToolCallRecordsPairResultsWithTheirCallsAcrossTheTree(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	root := &session.Session{WorkspaceID: 7, Role: "w"}
	if err := st.CreateSession(ctx, root); err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 7, Role: "w", ParentSessionID: &root.ID, Depth: 1}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	// 每条消息的写入时间按写的先后各差 1 毫秒 (库的缺省时间只到毫秒, 紧挨着写的几条会同一时刻).
	seqs, written, base := map[int64]int{}, 0, time.Now()
	add := func(s *session.Session, role, parts string) int {
		t.Helper()
		seq := seqs[s.ID]
		seqs[s.ID]++
		if err := st.AppendMessage(ctx, &session.Message{SessionID: s.ID, Seq: seq, Role: role, Kind: "", Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
		written++
		if _, err := st.q.ExecContext(ctx, `UPDATE agent_messages SET created_at = $3 WHERE session_id = $1 AND seq = $2`,
			s.ID, seq, base.Add(time.Duration(written)*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		return seq
	}
	add(root, "user", `[{"type":"text","text":"go"}]`)
	add(root, "assistant", `[{"type":"tool_call","tool_use_id":"id-a","provider_id":"p-a","name":"Bash","input":{"cmd":"ls"}},{"type":"tool_call","tool_use_id":"id-b","provider_id":"p-b","name":"Read","input":{}}]`)
	resultSeq := add(root, "user", `[{"type":"tool_result","tool_use_id":"id-b","output":"file","is_error":true},{"type":"tool_result","tool_use_id":"id-a","output":"listing"}]`)
	add(child, "user", `[{"type":"text","text":"sub"}]`)
	add(child, "assistant", `[{"type":"tool_call","tool_use_id":"id-c","name":"Glob","input":{"pattern":"*"}}]`)
	add(child, "user", `[{"type":"tool_result","tool_use_id":"id-c","output":"a.go"}]`)
	add(root, "assistant", `[{"type":"tool_call","tool_use_id":"dup","name":"Grep","input":{"n":1}}]`)
	add(root, "user", `[{"type":"tool_result","tool_use_id":"dup","output":"first"}]`)
	add(root, "assistant", `[{"type":"text","text":"再来"},{"type":"tool_call","tool_use_id":"dup","name":"Glob","input":{"n":2}}]`)
	lastSeq := add(root, "user", `[{"type":"tool_result","tool_use_id":"dup","output":"second"}]`)
	add(root, "user", `[{"type":"tool_result","tool_use_id":"ghost","output":"没有调用"}]`)
	add(root, "assistant", `[{"type":"tool_call","tool_use_id":"id-pending","name":"Bash","input":{}}]`) // 还没有结果
	if err := st.RecordToolCalls(ctx, []ToolCall{
		{SessionID: root.ID, RootSessionID: root.ID, WorkspaceID: 7, Role: "w", ToolUseID: "id-a", Tool: "Bash", Outcome: "ok"},
		{SessionID: root.ID, RootSessionID: root.ID, WorkspaceID: 7, Role: "w", ToolUseID: "id-b", Tool: "Read", Outcome: "error"},
		{SessionID: child.ID, RootSessionID: root.ID, WorkspaceID: 7, Role: "w", ToolUseID: "id-c", Tool: "Glob", Outcome: "ok"},
		{SessionID: root.ID, RootSessionID: root.ID, WorkspaceID: 7, Role: "w", Tool: "Grep", Outcome: "denied"},                      // 没有 tool_use_id 的行
		{SessionID: child.ID, RootSessionID: root.ID, WorkspaceID: 7, Role: "w", ToolUseID: "id-a", Tool: "Bash", Outcome: "timeout"}, // 别的会话的同名 id
	}); err != nil {
		t.Fatal(err)
	}

	list, err := st.ToolCallRecords(ctx, []int64{root.ID, child.ID}, nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id, tool, output, outcome, provider string
		session                             int64
	}
	var got []row
	for _, r := range list {
		got = append(got, row{r.ToolUseID, r.Tool, r.Output, r.Outcome, r.ProviderID, r.SessionID})
	}
	want := []row{
		{"id-b", "Read", "file", "error", "p-b", root.ID},
		{"id-a", "Bash", "listing", "ok", "p-a", root.ID},
		{"id-c", "Glob", "a.go", "ok", "", child.ID},
		{"dup", "Grep", "first", "", "", root.ID},
		{"dup", "Glob", "second", "", "", root.ID},
		{"ghost", "", "没有调用", "", "", root.ID},
	}
	if len(got) != len(want) {
		t.Fatalf("记录:\n%+v\nwant\n%+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条: %+v, want %+v", i, got[i], want[i])
		}
	}
	var in map[string]string
	if err := json.Unmarshal(list[1].Input, &in); err != nil || in["cmd"] != "ls" || list[1].Seq != resultSeq || list[1].Ord != 2 || list[0].Ord != 1 {
		t.Fatalf("入参原样, seq 是结果所在的消息: %s seq=%d ord=%d", list[1].Input, list[1].Seq, list[1].Ord)
	}
	if list[5].Input != nil {
		t.Fatalf("找不到调用的结果没有入参: %s", list[5].Input)
	}
	for i := 1; i < len(list); i++ {
		if list[i].At.Before(list[i-1].At) {
			t.Fatalf("按结果写入的时间排列: %v 在 %v 之后", list[i].At, list[i-1].At)
		}
	}

	page, err := st.ToolCallRecords(ctx, []int64{root.ID, child.ID}, &RecordPos{At: list[1].At, SessionID: list[1].SessionID, Seq: list[1].Seq, Ord: list[1].Ord}, 2)
	if err != nil || len(page) != 2 || page[0].ToolUseID != "id-c" || page[1].Output != "first" {
		t.Fatalf("从第二条之后读两条: %+v %v", page, err)
	}
	if only, err := st.ToolCallRecords(ctx, []int64{child.ID}, nil, 100); err != nil || len(only) != 1 || only[0].ToolUseID != "id-c" {
		t.Fatalf("只读子会话: %+v %v", only, err)
	}

	one, err := st.ToolCallRecord(ctx, root.ID, "dup")
	if err != nil || one.Seq != lastSeq || one.Output != "second" || one.Tool != "Glob" {
		t.Fatalf("按 id 读最近的一次: %+v %v", one, err)
	}
	if _, err := st.ToolCallRecord(ctx, child.ID, "id-a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("只在这个会话里找: %v", err)
	}
	if _, err := st.ToolCallRecord(ctx, root.ID, "id-pending"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("还没有结果的调用读不到: %v", err)
	}
}
