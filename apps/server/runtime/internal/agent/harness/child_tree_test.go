package harness

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 子会话是会话树里的普通会话: 人可以直接和它对话, 模型的几项从父会话派生时在用的值记下, 去掉的工具随祖先链.

// lastText 是请求最后一条消息里的文字 (上下文与输入一起).
func lastText(req loop.Request) string {
	var b strings.Builder
	for _, p := range req.Messages[len(req.Messages)-1].Parts {
		b.WriteString(p.Text)
		b.WriteString(p.Output)
	}
	return b.String()
}

// restart 关掉 e 的 Harness, 在同一个库上起一个新的 (同一份工具, 目录与模型) 并做重启矫正.
func restart(t *testing.T, e *env, cat testCatalog, m ModelPort, mcp MCP) *env {
	t.Helper()
	ctx := context.Background()
	if err := e.h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	h, err := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: Config{StopExitWait: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	h.mcp = mcp
	t.Cleanup(func() { h.Close(context.Background()) })
	if err := h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	return &env{h: h, st: e.st}
}

// childOf 是会话唯一的子会话.
func childOf(t *testing.T, e *env, parent int64) *session.Session {
	t.Helper()
	kids, err := e.h.Sessions(context.Background(), store.ListFilter{ParentSessionID: parent})
	if err != nil || len(kids) != 1 {
		t.Fatalf("应有一个子会话: %+v %v", derefAll(kids), err)
	}
	return kids[0]
}

// 子会话的 Role 声明了的模型, 思考模式与推理强度用它的; 没声明的记下父会话派生时实际在用的值 (父会话跟随全局默认时记解析出的模型 id),
// 不落到全局默认. 这是子会话自己的值: 父会话之后换模型, 重启, 人直接和子会话对话, 都还是它.
func TestAChildTakesWhatItsRoleLeavesOutFromTheParentsRound(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(func(_, r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "lead" && strings.Contains(lastText(req), "SPAWN-BOTH") {
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "p", Name: "SessionSpawn", Input: []byte(`{"description":"plain","prompt":"go","role":"plain"}`)},
				{Type: "tool_call", ToolUseID: "q", Name: "SessionSpawn", Input: []byte(`{"description":"picky","prompt":"go","role":"picky"}`)},
			}}, nil
		}
		return text("ok"), nil
	})
	port.known["m-default"] = true // 全局默认模型解析出的 id, 记在子会话上之后按 id 解析
	picky := &role.Role{Name: "picky", Prompt: "ROLE:picky", MaxTurns: 20, Model: "m1", Effort: "high"}
	e, cat := newConsoleEnv(t, db, port, nil, mkRole("lead", "SessionSpawn(plain, picky)"), mkRole("plain"), picky)
	ctx := context.Background()
	lead, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetThinking(ctx, lead.ID, "enabled"); err != nil {
		t.Fatal(err)
	}
	send(t, e, lead.ID, "SPAWN-BOTH")
	e.waitRoundsDone(t, lead.ID, 1)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: lead.ID})
	byRole := map[string]*session.Session{}
	for _, k := range kids {
		byRole[k.Role] = k
	}
	plain, pk := byRole["plain"], byRole["picky"]
	if plain == nil || pk == nil {
		t.Fatalf("两个子会话: %+v", derefAll(kids))
	}
	if plain.Model != "m-default" || plain.Thinking != "enabled" || plain.Effort != "" {
		t.Fatalf("Role 什么都没声明: 记下父会话在用的 (默认模型解析出的 id, 换过的思考模式): %+v", *plain)
	}
	if pk.Model != "" || pk.Thinking != "enabled" || pk.Effort != "" {
		t.Fatalf("Role 声明了模型与强度: 这两项跟随 Role, 思考模式记下父会话的: %+v", *pk)
	}
	e.waitRoundsDone(t, plain.ID, 1)
	e.waitRoundsDone(t, pk.ID, 1)
	if got := port.last("plain"); got.Model != "m-default" || got.Thinking != "enabled" || got.Effort != "" {
		t.Fatalf("plain 的模型调用: %+v", got)
	}
	if got := port.last("picky"); got.Model != "m1" || got.Thinking != "enabled" || got.Effort != "high" {
		t.Fatalf("picky 的模型调用: %+v", got)
	}

	// 父会话换模型与思考模式, 再重启: 人直接和子会话对话, 用的还是派生时记下的.
	if err := e.h.SetModel(ctx, lead.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetThinking(ctx, lead.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	e2 := restart(t, e, cat, port, nil)
	send(t, e2, plain.ID, "PERSON-HELLO")
	e2.waitRoundsDone(t, plain.ID, 2)
	if got := port.last("plain"); got.Model != "m-default" || got.Thinking != "enabled" {
		t.Fatalf("父会话之后换模型不影响已派生的子会话: %+v", got)
	}
}

// 子会话最终可用工具为自身与祖先链每一层可用工具的交集 (childAllowed ∩ ancestorAllowed), 作用于所有工具 (含伴随工具与动态 MCP 工具);
// 子会话 Role 声明了而祖先没有的工具不会生效 (委派不扩权). 人直接和子会话对话时一样. 每一轮按持久化祖先链与 Role 现行定义重算: 重启后照旧, 祖先 Role 改了随之改.
func TestAChildIntersectsToolsWithEveryAncestor(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(nil)
	// lead 拥有 SessionSpawn(mid), StepGet, StepList, mcp.ping.*; 没有 AskUserQuestion, Bash, mcp__srv__echo
	lead := mkRole("lead", "SessionSpawn(mid)", "StepGet", "StepList", "mcp.ping.*")
	// mid 拥有 SessionSpawn(leaf), StepGet, Bash, mcp.*; 没有 StepList
	mid := mkRole("mid", "SessionSpawn(leaf)", "StepGet", "Bash", "mcp.*")
	// leaf 声明 AskUserQuestion, Bash, StepList, StepGet, mcp.*
	leaf := mkRole("leaf", "AskUserQuestion", "Bash", "StepList", "StepGet", "mcp.*")
	e, _ := newConsoleEnv(t, db, port, nil, lead, mid, leaf)
	mcp := fakeMCP{defs: []tool.Def{
		{Name: "mcp__srv__echo", Description: "echo", Schema: []byte(`{"type":"object"}`)},
		{Name: "mcp__ping__ok", Description: "ping", Schema: []byte(`{"type":"object"}`)},
	}}
	e.h.mcp = mcp
	ctx := context.Background()
	top, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lead"})
	if err != nil {
		t.Fatal(err)
	}
	m := &session.Session{WorkspaceID: 1, ParentSessionID: &top.ID, Depth: 1, Role: "mid"}
	if err := e.st.CreateSession(ctx, m); err != nil {
		t.Fatal(err)
	}
	l := &session.Session{WorkspaceID: 1, ParentSessionID: &m.ID, Depth: 2, Role: "leaf"}
	if err := e.st.CreateSession(ctx, l); err != nil {
		t.Fatal(err)
	}
	tools := func(e *env, id int64) []string {
		t.Helper()
		meta, err := e.h.SessionMeta(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, s := range meta.Tools {
			out = append(out, s.Name)
		}
		return out
	}
	check := func(what string, got []string, has, lacks []string) {
		t.Helper()
		for _, n := range has {
			if !slices.Contains(got, n) {
				t.Errorf("%s 应带 %s: %v", what, n, got)
			}
		}
		for _, n := range lacks {
			if slices.Contains(got, n) {
				t.Errorf("%s 不该带 %s: %v", what, n, got)
			}
		}
	}
	check("lead", tools(e, top.ID), []string{"SessionSpawn", "StepGet", "StepList", "mcp__ping__ok"}, []string{"AskUserQuestion", "Bash", "mcp__srv__echo"})
	check("mid", tools(e, m.ID), []string{"SessionSpawn", "StepGet", "BugReportCreate", "mcp__ping__ok"},
		[]string{"AskUserQuestion", "Bash", "Monitor", "StepList", "mcp__srv__echo"})
	check("leaf", tools(e, l.ID), []string{"StepGet", "BugReportCreate", "mcp__ping__ok"},
		[]string{"AskUserQuestion", "Bash", "Monitor", "TaskStop", "StepList", "mcp__srv__echo"})

	// 人直接和最深的子会话对话: 交给模型的工具同样受祖先链求交约束.
	send(t, e, l.ID, "PERSON-HELLO")
	e.waitRoundsDone(t, l.ID, 1)
	var offered []string
	for _, s := range port.last("leaf").Tools {
		offered = append(offered, s.Name)
	}
	check("leaf 的模型调用", offered, []string{"StepGet", "mcp__ping__ok"}, []string{"AskUserQuestion", "Bash", "StepList", "mcp__srv__echo"})

	// 重启: 祖先链在库里, 照旧; lead 补上 Bash 与 mcp.* 后, 子孙随之获得 Bash, Monitor, TaskStop 与 mcp__srv__echo.
	same := testCatalog{"lead": lead, "mid": mid, "leaf": leaf}
	e2 := restart(t, e, same, port, mcp)
	check("重启后的 leaf", tools(e2, l.ID), []string{"StepGet", "mcp__ping__ok"}, []string{"AskUserQuestion", "Bash", "StepList", "mcp__srv__echo"})
	expanded := mkRole("lead", "SessionSpawn(mid)", "StepGet", "StepList", "Bash", "mcp.*")
	e3 := restart(t, e2, testCatalog{"lead": expanded, "mid": mid, "leaf": leaf}, port, mcp)
	check("lead 放宽定义之后的 leaf", tools(e3, l.ID), []string{"Bash", "Monitor", "TaskStop", "mcp__srv__echo", "mcp__ping__ok"}, []string{"AskUserQuestion", "StepList"})
}

// treeModel: lead 按输入里的记号派生 helper, 或用 SendMessage 再问它; helper 回它看到的记号. 收到 helper 的结果时 lead 回 "lead notified".
func treeModel(helper *atomic.Int64) *scriptModel {
	return &scriptModel{handler: func(r string, req loop.Request, _ int) (loop.Reply, error) {
		in := lastText(req)
		switch r {
		case "helper":
			for _, mark := range []string{"PARENT-AGAIN", "PERSON-HELLO", "TASK-START"} {
				if strings.Contains(in, mark) {
					return text("helper saw " + mark), nil
				}
			}
		case "lead":
			switch {
			case strings.Contains(in, "task-notification"):
				return text("lead notified"), nil
			case strings.Contains(in, "SPAWN-NOW"):
				return call("s", "SessionSpawn", `{"description":"help","prompt":"TASK-START","role":"helper"}`), nil
			case strings.Contains(in, "ASK-AGAIN"):
				return call("m", "SendMessage", fmt.Sprintf(`{"to":"%d","message":"PARENT-AGAIN"}`, helper.Load())), nil
			}
		}
		return text("ok"), nil
	}}
}

// awaited 读库里子会话上"父会话在等它的结果"的标记.
func awaited(t *testing.T, db *sql.DB, id int64) bool {
	t.Helper()
	var v bool
	if err := db.QueryRowContext(context.Background(), `SELECT awaited FROM agent_sessions WHERE id=$1`, id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// 子会话的结果交回之后, 它就是一个普通会话: 人和它的对话结果留在它自己的历史里, 父会话不被叫醒 (重启之后也一样, 标记在库里);
// 父会话再用 SendMessage 问它, 结果又交回.
func TestTalkingToAChildAfterItsResultCameBackStaysWithTheChild(t *testing.T) {
	db := openDB(t)
	var helperID atomic.Int64
	m := treeModel(&helperID)
	cat := testCatalog{"lead": mkRole("lead", "SessionSpawn(helper)"), "helper": mkRole("helper")}
	e, _ := newEnvFull(t, db, m, Config{}, nil, cat["lead"], cat["helper"])
	ctx := context.Background()
	lead, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lead", Input: "SPAWN-NOW"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, lead.ID, 2) // 派生; 收到结果
	helper := childOf(t, e, lead.ID)
	helperID.Store(helper.ID)
	if !strings.Contains(e.historyText(t, lead.ID), "helper saw TASK-START") || awaited(t, db, helper.ID) {
		t.Fatalf("委派的结果交回, 父会话不再等:\n%s", e.historyText(t, lead.ID))
	}

	quiet := func(e *env, rounds int) {
		t.Helper()
		cur := mustSession(t, e, lead.ID)
		if roundsDone(cur) != 2 || cur.Status != session.Stopped || cur.Queued() {
			t.Fatalf("和子会话的对话不交回父会话, 父会话不被叫醒: %+v", *cur)
		}
		if n := mustCount(t, db, `SELECT count(*) FROM agent_sessions WHERE id=$1 AND notification IS NOT NULL`, helper.ID); n != 0 {
			t.Fatalf("子会话上不记要交回的结果: %d", n)
		}
		if !strings.Contains(e.historyText(t, helper.ID), "helper saw PERSON-HELLO") {
			t.Fatalf("对话的结果在子会话自己的历史里:\n%s", e.historyText(t, helper.ID))
		}
		if got := roundsDone(mustSession(t, e, helper.ID)); got != rounds {
			t.Fatalf("子会话跑了 %d 轮, 应是 %d", got, rounds)
		}
	}
	send(t, e, helper.ID, "PERSON-HELLO")
	e.waitRoundsDone(t, helper.ID, 2)
	quiet(e, 2)

	e2 := restart(t, e, cat, m, nil)
	send(t, e2, helper.ID, "PERSON-HELLO")
	e2.waitRoundsDone(t, helper.ID, 3)
	quiet(e2, 3)

	// 父会话再问: 父会话又在等, 子会话停下时结果交回.
	send(t, e2, lead.ID, "ASK-AGAIN")
	e2.waitRoundsDone(t, lead.ID, 4)
	if h := e2.historyText(t, lead.ID); !strings.Contains(h, "helper saw PARENT-AGAIN") || strings.Contains(h, "helper saw PERSON-HELLO") {
		t.Fatalf("父会话只收到它问的那一次的结果:\n%s", h)
	}
	if awaited(t, db, helper.ID) {
		t.Fatal("结果交回之后父会话不再等")
	}
}

// 父会话等着子会话 (run_in_background=false) 时人插话: 插话进了子会话的这一轮, 子会话停下时的结果照常交回父会话, 带着插话的影响.
func TestAnInterjectionWhileTheParentWaitsShapesTheResult(t *testing.T) {
	db := openDB(t)
	gate, blocked := make(chan struct{}), make(chan struct{})
	var helperStep atomic.Int32
	m := &scriptModel{handler: func(r string, req loop.Request, _ int) (loop.Reply, error) {
		in := lastText(req)
		switch r {
		case "lead":
			if strings.Contains(in, "SPAWN-WAIT") {
				return call("s", "SessionSpawn", `{"description":"help","prompt":"TASK-START","role":"helper","run_in_background":false}`), nil
			}
			for _, p := range req.Messages[len(req.Messages)-1].Parts {
				if p.Type == "tool_result" {
					return text("lead saw: " + p.Output), nil
				}
			}
		case "helper":
			if helperStep.Add(1) == 1 {
				close(blocked)
				<-gate
				return call("r", "StepList", `{}`), nil
			}
			if strings.Contains(in, "PERSON-NOTE") {
				return text("helper heard the note"), nil
			}
			return text("helper without the note"), nil
		}
		return text("ok"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("lead", "SessionSpawn(helper)", "StepList"), mkRole("helper", "StepList"))
	ctx := context.Background()
	lead, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lead", Input: "SPAWN-WAIT"})
	if err != nil {
		t.Fatal(err)
	}
	waitCh(t, blocked)
	helper := childOf(t, e, lead.ID)
	send(t, e, helper.ID, "PERSON-NOTE")
	close(gate)
	done := e.waitRoundsDone(t, lead.ID, 1)
	if got := e.reply(done); !strings.Contains(got, "lead saw: helper heard the note") {
		t.Fatalf("父会话等到的结果带着插话的影响: %q\n%s", got, e.historyText(t, lead.ID))
	}
	if awaited(t, db, helper.ID) {
		t.Fatal("结果交回之后父会话不再等")
	}
}

// 父会话停下, 交互随之结束: 之后人和子会话的对话结果不交回, 父会话不被叫醒.
func TestAStoppedParentNoLongerAwaitsItsChild(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var first atomic.Bool
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, _ int) (loop.Reply, error) {
		switch {
		case r == "lead" && strings.Contains(lastText(req), "SPAWN-NOW"):
			return call("s", "SessionSpawn", `{"description":"help","prompt":"TASK-START","role":"helper"}`), nil
		case r == "helper" && first.CompareAndSwap(false, true):
			close(started)
			<-ctx.Done()
			return loop.Reply{}, ctx.Err()
		}
		return text("ok"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("lead", "SessionSpawn(helper)"), mkRole("helper"))
	ctx := context.Background()
	lead, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "lead", Input: "SPAWN-NOW"})
	if err != nil {
		t.Fatal(err)
	}
	waitCh(t, started)
	helper := childOf(t, e, lead.ID)
	if !awaited(t, db, helper.ID) {
		t.Fatal("委派入队时父会话在等")
	}
	if err := e.h.Stop(ctx, lead.ID); err != nil {
		t.Fatal(err)
	}
	if awaited(t, db, helper.ID) {
		t.Fatal("父会话停下, 不再等")
	}
	rounds := roundsDone(mustSession(t, e, lead.ID))
	send(t, e, helper.ID, "PERSON-HELLO")
	e.waitRoundsDone(t, helper.ID, 2)
	if cur := mustSession(t, e, lead.ID); roundsDone(cur) != rounds || cur.Queued() {
		t.Fatalf("父会话不被叫醒: %+v", *cur)
	}
}
