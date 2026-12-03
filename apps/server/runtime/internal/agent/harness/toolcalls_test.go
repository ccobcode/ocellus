package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 一批工具调用的各种结局都写进调用记录 (正常, 报错, 不存在, 超时, 被 hook 拒绝), 执行了的带用时;
// 统计对照 Role 的工具集: 提供了却没调用过的工具也列出, 不存在的工具标为未注册.
func TestToolCallsAreRecordedAndReportedAgainstRoleTools(t *testing.T) {
	db := openDB(t)
	fails := tool.Def{Name: "Fails", Description: "fails", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		return tool.Result{Output: "boom", IsError: true}
	}}
	slow := tool.Def{Name: "Slow", Description: "slow", Timeout: 50 * time.Millisecond, Call: func(ctx context.Context, _ tool.Env, _ json.RawMessage) tool.Result {
		<-ctx.Done()
		return tool.Text("late")
	}}
	idle := tool.Def{Name: "Idle", Description: "never called", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("") }}
	batch := loop.Reply{Stop: "tool_use"}
	for _, c := range [][3]string{{"a", "Read", `{}`}, {"b", "Fails", `{}`}, {"c", "Ghost", `{}`}, {"d", "Slow", `{}`}, {"e", "Read", `{"deny":true}`}} {
		batch.Parts = append(batch.Parts, loop.Part{Type: "tool_call", ToolUseID: c[0], Name: c[1], Input: json.RawMessage(c[2])})
	}
	m := okModelWith(func(step int) loop.Reply {
		if step == 0 {
			return batch
		}
		return text("done")
	})
	e, _ := newEnvFull(t, db, m, Config{}, []tool.Def{fails, slow, idle}, mkRole("worker", "Read", "Fails", "Slow", "Idle"))
	if err := e.h.RegisterHook(hook.Hook{Name: "deny", Event: hook.PreToolUse, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		if strings.Contains(string(in.ToolInput), "deny") {
			return denyOut("规则不许"), nil
		}
		return hook.Output{}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 3, Role: "worker", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)

	rows, err := db.Query(`SELECT tool, outcome, ms IS NOT NULL, error, root_session_id, workspace_id, role FROM agent_tool_calls WHERE session_id=$1 ORDER BY id`, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var tool, outcome, errText, role string
		var timed bool
		var root, workspace int64
		if err := rows.Scan(&tool, &outcome, &timed, &errText, &root, &workspace, &role); err != nil {
			t.Fatal(err)
		}
		if root != s.ID || workspace != 3 || role != "worker" {
			t.Errorf("调用记录要带上顶层会话, 工作空间与 Role: %d %d %s", root, workspace, role)
		}
		if (outcome == "ok") != (errText == "") {
			t.Errorf("%s %s: 失败才记结果的开头, 记的是 %q", tool, outcome, errText)
		}
		got = append(got, tool+":"+outcome+map[bool]string{true: "+ms", false: ""}[timed])
	}
	want := "Read:ok+ms Fails:error+ms Ghost:unknown Slow:timeout+ms Read:denied"
	if strings.Join(got, " ") != want {
		t.Fatalf("调用记录 = %s\nwant   %s", strings.Join(got, " "), want)
	}

	report, err := e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]ToolUsage{}
	for _, u := range report.Tools {
		tools[u.Name] = u
	}
	if u := tools["Idle"]; !u.Registered || u.Calls != 0 || u.Offered != 1 || strings.Join(u.Roles, ",") != "worker" || u.PromptTokens == 0 {
		t.Errorf("提供了却没调用过的工具也要列出: %+v", u)
	}
	if u := tools["Ghost"]; u.Registered || u.Unknown != 1 || len(u.Failures) != 1 {
		t.Errorf("不存在的工具标为未注册, 带上失败: %+v", u)
	}
	if u := tools["Read"]; u.Calls != 2 || u.OK != 1 || u.Denied != 1 || u.Sessions != 1 {
		t.Errorf("Read: %+v", u)
	}
	if u := tools["Slow"]; u.Timeouts != 1 || u.AvgMs < 50 {
		t.Errorf("超时的调用有用时: %+v", u)
	}

	// 限定到别的 Role: 这个会话的调用与 worker 的工具都不在范围里
	other, err := e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0), Role: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	if len(other.Tools) != 0 {
		t.Errorf("范围里没有会话时不列工具: %+v", other.Tools)
	}

	// Skill 的调用记下要加载的 Skill; 作用领域是加载到的那个 Skill 的 (见 TestProjectSkillsFollowTheSessionsWorkspace), 名字不存在时为空
	e.h.recordToolCalls(s, []loop.CallRecord{{
		Call: loop.ToolCall{Name: "Skill", Input: json.RawMessage(`{"skill":"acme:review","args":"x"}`)}, Outcome: loop.CallOK, Executed: true, Ms: 3,
	}, {
		Call: loop.ToolCall{Name: "Skill", Input: json.RawMessage(`{"skill":"nope"}`)}, Outcome: loop.CallError, Result: loop.ToolResult{Output: "Unknown skill \"nope\"", IsError: true},
	}})
	rows, err = db.Query(`SELECT skill, skill_scope FROM agent_tool_calls WHERE tool='Skill' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	got = nil
	for rows.Next() {
		var skill, scope string
		if err := rows.Scan(&skill, &scope); err != nil {
			t.Fatal(err)
		}
		got = append(got, skill+":"+scope)
	}
	if want := "acme:review: nope:"; strings.Join(got, " ") != want {
		t.Errorf("Skill 调用: %s\nwant %s", strings.Join(got, " "), want)
	}
}
