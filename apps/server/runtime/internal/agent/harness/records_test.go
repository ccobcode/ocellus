package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 会话的工具调用记录: 一批调用的每个结果配上它的调用 (tool_use_id 是 Ocellus 的, 模型给的 id 在 provider_id), 结局来自调用记录;
// 输出超过上限按字符截断并标 truncated; 按 cursor 翻页; 可连同子会话; 按 id 读一条; 会话不存在, 没有这次调用, cursor 不对都报错.
func TestToolCallRecordsCarryTheOutcomeAndTruncateTheOutput(t *testing.T) {
	db := openDB(t)
	fails := tool.Def{Name: "Fails", Description: "fails", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		return tool.Result{Output: "boom", IsError: true}
	}}
	long := strings.Repeat("证", ToolCallOutputLimit+3000)
	big := tool.Def{Name: "Big", Description: "big", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text(long) }}
	batch := loop.Reply{Stop: "tool_use"}
	for _, c := range [][3]string{{"a", "Read", `{"path":"x"}`}, {"b", "Fails", `{}`}, {"c", "Ghost", `{}`}, {"d", "Big", `{}`}} {
		batch.Parts = append(batch.Parts, loop.Part{Type: "tool_call", ToolUseID: c[0], Name: c[1], Input: json.RawMessage(c[2])})
	}
	m := okModelWith(func(step int) loop.Reply {
		if step == 0 {
			return batch
		}
		return text("done")
	})
	e, _ := newEnvFull(t, db, m, Config{MaxToolOutput: ToolCallOutputLimit + 5000}, []tool.Def{fails, big}, mkRole("worker", "Read", "Fails", "Big"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 3, Role: "worker", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)

	list, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: s.ID})
	if err != nil || len(list) != 4 {
		t.Fatalf("四次调用各一条: %+v %v", list, err)
	}
	var got []string
	for _, r := range list {
		got = append(got, r.ProviderID+":"+r.Tool+":"+r.Outcome)
		if !strings.HasPrefix(r.ToolUseID, "toolu_ocellus_") || r.SessionID != s.ID || r.Seq != list[0].Seq || r.Cursor == "" {
			t.Fatalf("一条记录: %+v", r)
		}
	}
	if strings.Join(got, " ") != "a:Read:ok b:Fails:error c:Ghost:unknown d:Big:ok" {
		t.Fatalf("配对与结局: %s", strings.Join(got, " "))
	}
	if !sameJSON(string(list[0].Input), `{"path":"x"}`) || list[0].Output != "file content" || list[1].Output != "boom" || list[0].Truncated {
		t.Fatalf("入参与输出: %s %q %q", list[0].Input, list[0].Output, list[1].Output)
	}
	if r := list[3]; !r.Truncated || utf8.RuneCountInString(r.Output) != ToolCallOutputLimit || !strings.HasPrefix(long, r.Output) {
		t.Fatalf("超过上限按字符截断: truncated=%v, %d 个字符", r.Truncated, utf8.RuneCountInString(r.Output))
	}

	first, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: s.ID, Limit: 2})
	if err != nil || len(first) != 2 {
		t.Fatalf("一页两条: %+v %v", first, err)
	}
	rest, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: s.ID, After: first[1].Cursor})
	if err != nil || len(rest) != 2 || rest[0].ToolUseID != list[2].ToolUseID || rest[1].ToolUseID != list[3].ToolUseID {
		t.Fatalf("从上一页最后一条的 cursor 接着读: %+v %v", rest, err)
	}

	// 子会话里的调用记子会话的 id, 连同子会话时按时间排在后面.
	child := &session.Session{WorkspaceID: 3, Role: "worker", ParentSessionID: &s.ID, Depth: 1}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	for i, parts := range []string{
		`[{"type":"tool_call","tool_use_id":"toolu_ocellus_child","name":"Read","input":{}}]`,
		`[{"type":"tool_result","tool_use_id":"toolu_ocellus_child","output":"child out"}]`,
	} {
		role := map[int]string{0: "assistant", 1: "user"}[i]
		if err := e.st.AppendMessage(ctx, &session.Message{SessionID: child.ID, Seq: i, Role: role, Parts: json.RawMessage(parts)}); err != nil {
			t.Fatal(err)
		}
	}
	tree, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: s.ID, IncludeDescendants: true})
	if err != nil || len(tree) != 5 || tree[4].SessionID != child.ID || tree[4].Output != "child out" || tree[4].Outcome != "" {
		t.Fatalf("连同子会话: %+v %v", tree, err)
	}

	one, err := e.h.ToolCallRecord(ctx, s.ID, list[1].ToolUseID)
	if err != nil || one.ProviderID != "b" || one.Outcome != "error" || one.Cursor != list[1].Cursor {
		t.Fatalf("按 id 读一条: %+v %v", one, err)
	}
	if _, err := e.h.ToolCallRecord(ctx, s.ID, "toolu_ocellus_child"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("子会话的调用不在这个会话里: %v", err)
	}
	if _, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: 999999}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
	if _, err := e.h.ToolCallRecords(ctx, ToolCallRecordQuery{SessionID: s.ID, After: "12-3"}); !errors.Is(err, ErrBadCursor) {
		t.Fatalf("after 不是 cursor: %v", err)
	}
}
