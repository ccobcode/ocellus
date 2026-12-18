package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 控制台用的能力: 单会话换模型, 用量, 会话透视.

// modelsPort 是认得几个模型 id 的模型端口: 空串是默认模型 "m-default", 别的 id 不在 known 里就解析失败. 记下每次调用用的模型与系统提示.
type modelsPort struct {
	known   map[string]bool
	handler func(model, role string, req loop.Request, step int) (loop.Reply, error)

	mu    sync.Mutex
	calls []modelCall
}

type modelCall struct {
	Model     string
	Thinking  string
	Effort    string
	MaxOutput int
	Role      string
	System    []string
	Tools     []loop.ToolSpec
}

func newModelsPort(handler func(model, role string, req loop.Request, step int) (loop.Reply, error)) *modelsPort {
	return &modelsPort{known: map[string]bool{"m1": true, "m2": true}, handler: handler}
}

func (m *modelsPort) Fallback(context.Context, loop.Profile, error, int) (loop.Profile, string, bool) {
	return loop.Profile{}, "", false
}

func (m *modelsPort) Resolve(_ context.Context, id string) (loop.Profile, error) {
	if id == "" {
		return loop.Profile{Model: "m-default", Window: 200_000}, nil
	}
	if !m.known[id] {
		return loop.Profile{}, fmt.Errorf("没有模型 %s", id)
	}
	p := loop.Profile{Model: id, Window: 200_000}
	if id == "m1" {
		p.ThinkingOff = "disabled" // 关得掉思考的模型
	}
	return p, nil
}

func (m *modelsPort) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	model, r, step := req.Profile.Model, roleOf(req), stepOf(req)
	m.mu.Lock()
	m.calls = append(m.calls, modelCall{
		Model: model, Thinking: req.Thinking, Effort: req.Effort, MaxOutput: req.MaxOutput, Role: r, System: req.System, Tools: req.Tools,
	})
	m.mu.Unlock()
	if m.handler == nil {
		rep := text("ok")
		rep.Usage = loop.Usage{Input: 100, Output: 10, CacheRead: 40}
		return rep, nil
	}
	return m.handler(model, r, req, step)
}

// modelsOf 是某个 Role 的各次调用用的模型 (按先后).
func (m *modelsPort) modelsOf(r string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, c := range m.calls {
		if c.Role == r {
			out = append(out, c.Model)
		}
	}
	return out
}

func (m *modelsPort) last(r string) modelCall {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.calls) - 1; i >= 0; i-- {
		if m.calls[i].Role == r {
			return m.calls[i]
		}
	}
	return modelCall{}
}

func newConsoleEnv(t *testing.T, db *sql.DB, m ModelPort, ws Workspaces, roles ...*role.Role) (*env, testCatalog) {
	t.Helper()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	reg := builtinRegistry()
	cat := testCatalog{}
	for _, r := range roles {
		cat[r.Name] = r
	}
	_ = reg.Register(tool.Def{Name: "Read", Description: "read", ReadOnly: true,
		Call: func(_ context.Context, _ tool.Env, in json.RawMessage) tool.Result {
			if strings.Contains(string(in), "bad") {
				return tool.Errorf("读不了")
			}
			return tool.Text("file content")
		}})
	if ws == nil {
		ws = testWorkspaces{}
	}
	h, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: cat, Model: m, Workspaces: ws, Config: Config{StopExitWait: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return &env{h: h, st: st}, cat
}

func send(t *testing.T, e *env, id int64, text string) {
	t.Helper()
	if err := e.h.Send(context.Background(), id, SendParams{Text: text}); err != nil {
		t.Fatal(err)
	}
}

// 给会话换模型, 下一轮生效 (进行中的轮不受影响); 空串恢复跟随 Role (没声明就跟随全局默认); 模型不存在报错, 会话不变;
// Role 没声明模型的子会话记下父会话派生时在用的模型, 父会话之后换模型不影响它.
func TestAChangedModelTakesEffectOnTheNextRoundAndAChildKeepsTheParentsModel(t *testing.T) {
	db := openDB(t)
	release := make(chan struct{})
	var once sync.Once
	port := newModelsPort(func(model, r string, req loop.Request, step int) (loop.Reply, error) {
		input, afterTool := "", false
		for _, p := range req.Messages[len(req.Messages)-1].Parts {
			input += p.Text
			afterTool = afterTool || p.Type == "tool_result"
		}
		if r == "parent" && !afterTool {
			switch input {
			case "spawn":
				return call("s1", "SessionSpawn", `{"description":"d","prompt":"p","role":"child"}`), nil
			case "hold":
				once.Do(func() { <-release }) // 这一轮卡在模型调用里, 期间换模型
			}
		}
		return text("ok"), nil
	})
	e, _ := newConsoleEnv(t, db, port, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "plain"})
	if err != nil {
		t.Fatal(err)
	}
	if s.Model != "" {
		t.Fatalf("没换过的会话跟随默认模型: %q", s.Model)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if got := port.modelsOf("parent"); len(got) != 1 || got[0] != "m-default" {
		t.Fatalf("第一轮用默认模型: %v", got)
	}

	// 进行中的轮不受影响: 卡住第二轮, 换模型, 放开 —— 第二轮仍用旧模型, 第三轮才用新的.
	send(t, e, s.ID, "hold")
	waitFor(t, "第二轮开跑", func() bool { return len(port.modelsOf("parent")) == 2 })
	if err := e.h.SetModel(ctx, s.ID, "m1"); err != nil {
		t.Fatal(err)
	}
	close(release)
	e.waitRoundsDone(t, s.ID, 2)
	if got := port.modelsOf("parent"); got[1] != "m-default" {
		t.Fatalf("进行中的轮不受影响: %v", got)
	}
	send(t, e, s.ID, "plain")
	e.waitRoundsDone(t, s.ID, 3)
	if got := port.modelsOf("parent"); got[2] != "m1" {
		t.Fatalf("换了模型, 下一轮生效: %v", got)
	}

	// 派生的子会话: 它的 Role ("child") 没声明模型, 记下父会话这一轮在用的 "m2", 不落到全局默认; 父会话之后换模型不改它.
	if err := e.h.SetModel(ctx, s.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	send(t, e, s.ID, "spawn")
	e.waitRoundsDone(t, s.ID, 4)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 || kids[0].Model != "m2" {
		t.Fatalf("子会话记下父会话在用的模型: %+v", kids)
	}
	e.waitRoundsDone(t, kids[0].ID, 1)
	if got := port.modelsOf("child"); len(got) != 1 || got[0] != "m2" {
		t.Fatalf("子会话的 Role 没声明模型, 用父会话的 m2: %v", got)
	}
	if err := e.h.SetModel(ctx, s.ID, "m1"); err != nil {
		t.Fatal(err)
	}
	if kid, _ := e.h.Session(ctx, kids[0].ID); kid.Model != "m2" {
		t.Fatalf("父会话之后换模型不改已派生的子会话: %q", kid.Model)
	}

	// 模型不存在: 报错, 会话不变.
	if err := e.h.SetModel(ctx, s.ID, "nope"); !errors.Is(err, ErrNoSuchModel) {
		t.Fatalf("不存在的模型: %v", err)
	}
	if cur, _ := e.h.Session(ctx, s.ID); cur.Model != "m1" {
		t.Fatalf("报错之后会话不变: %q", cur.Model)
	}
	// 空串恢复跟随默认模型.
	if err := e.h.SetModel(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	send(t, e, s.ID, "plain")
	e.waitRoundsDone(t, s.ID, 5)
	if cur, got := mustSession(t, e, s.ID), port.modelsOf("parent"); cur.Model != "" || got[len(got)-1] != "m-default" {
		t.Fatalf("恢复默认: model %q, %v", cur.Model, got)
	}
	if err := e.h.SetModel(ctx, 999999, "m1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
}

// Role 可以声明默认的模型, 思考模式与推理强度 (会话没换过时用). 会话自己换过的值优先; 换回空串不是跟着裸的全局默认, 是跟着 Role 声明的值.
func TestARoleCanDeclareItsDefaultModelThinkingAndEffort(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(nil)
	specialist := &role.Role{
		Name: "specialist", Prompt: "ROLE:specialist", MaxTurns: 20,
		Model: "m1", Thinking: "enabled", Effort: "high",
	}
	e, _ := newConsoleEnv(t, db, port, nil, specialist)
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "specialist", Input: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if got := port.last("specialist"); got.Model != "m1" || got.Thinking != "enabled" || got.Effort != "high" {
		t.Fatalf("没换过的会话跟随 Role 声明的默认值: %+v", got)
	}

	// 会话自己换过的值优先于 Role 声明的.
	if err := e.h.SetModel(ctx, s.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetThinking(ctx, s.ID, "disabled"); err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetEffort(ctx, s.ID, "low"); err != nil {
		t.Fatal(err)
	}
	send(t, e, s.ID, "plain")
	e.waitRoundsDone(t, s.ID, 2)
	if got := port.last("specialist"); got.Model != "m2" || got.Thinking != "disabled" || got.Effort != "low" {
		t.Fatalf("会话自己换过的值优先: %+v", got)
	}

	// 空串恢复跟随 Role 声明的值 (不是裸的全局默认: 全局默认是 m-default, Role 声明的是 m1).
	if err := e.h.SetModel(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetThinking(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	if err := e.h.SetEffort(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	send(t, e, s.ID, "plain")
	e.waitRoundsDone(t, s.ID, 3)
	if got := port.last("specialist"); got.Model != "m1" || got.Thinking != "enabled" || got.Effort != "high" {
		t.Fatalf("空串恢复跟随 Role 声明的值: %+v", got)
	}
}

// 每次模型调用记一条用量 (模型是这次实际用的, 不是会话上的设置), 压缩摘要的调用记为 compaction; 会话的累计用量与上下文大小从中算出.
func TestEveryModelCallRecordsUsageWithTheModelItUsed(t *testing.T) {
	db := openDB(t)
	var first sync.Once
	port := newModelsPort(func(model, r string, req loop.Request, step int) (loop.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		for _, p := range last.Parts {
			if p.Type == "text" && strings.Contains(p.Text, "compact the conversation above") { // 摘要请求
				rep := text("<summary>之前做了点事</summary>")
				rep.Usage = loop.Usage{Input: 11, Output: 2}
				return rep, nil
			}
		}
		compacting := false
		first.Do(func() { compacting = true })
		if compacting {
			rep := call("c1", "Read", `{}`)
			rep.Usage = loop.Usage{Input: 190_000, Output: 20, CacheRead: 100_000, CacheWrite: 1000, Reasoning: 3}
			return rep, nil
		}
		rep := text("done")
		rep.Usage = loop.Usage{Input: 5000, Output: 7}
		return rep, nil
	})
	e, _ := newConsoleEnv(t, db, port, nil, mkRole("worker", "Read"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 3, Role: "worker", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)

	aggs, err := e.h.UsageAggregates(ctx, UsageQuery{From: time.Unix(0, 0), SessionID: s.ID})
	if err != nil {
		t.Fatal(err)
	}
	kinds := map[string]UsageAggregate{}
	for _, a := range aggs {
		if a.Model != "m-default" || a.Role != "worker" || a.WorkspaceID != 3 { // 会话没换过模型: 记的是实际用的默认模型, 不是会话上的空串
			t.Fatalf("用量归到会话的 Role, 工作空间与实际用的模型: %+v", a)
		}
		kinds[a.Kind] = a
	}
	if turn, comp := kinds["turn"], kinds["compaction"]; turn.Requests != 2 || turn.Input != 195_000 || turn.Output != 27 || turn.Cached != 100_000 ||
		turn.CacheWrite != 1000 || turn.Reasoning != 3 || comp.Requests != 1 || comp.Input != 11 || comp.Output != 2 {
		t.Fatalf("按种类汇总: %+v", kinds)
	}

	u, err := e.h.SessionUsage(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if u.InputTokens != 195_011 || u.OutputTokens != 29 || u.CachedInputTokens != 100_000 || u.CacheCreationInputTokens != 1000 || u.ReasoningOutputTokens != 3 ||
		u.Requests != 3 || u.ContextTokens != 5007 || u.Model != "m-default" || u.ContextWindow != 200_000 {
		t.Fatalf("会话累计的用量: %+v", u)
	}
	// 会话删了, 用量还在汇总里.
	if err := e.h.Delete(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if aggs, _ := e.h.UsageAggregates(ctx, UsageQuery{From: time.Unix(0, 0), WorkspaceID: 3}); len(aggs) == 0 {
		t.Fatal("用量不随会话删除")
	}
}

// 会话透视的系统提示词与工具集就是真实运行的那一份 (同一个组装), 按会话当前的 Role 与工作空间现算; 统计, 用量与运行时信息随之给出.
func TestSessionMetaShowsWhatTheRoundActuallyUses(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(func(model, r string, req loop.Request, step int) (loop.Reply, error) {
		var rep loop.Reply
		switch step {
		case 0:
			rep = loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "a", Name: "Read", Input: json.RawMessage(`{"file_path":"x"}`)},
				{Type: "tool_call", ToolUseID: "b", Name: "Read", Input: json.RawMessage(`{"file_path":"bad"}`)},
			}}
		default:
			rep = text("done")
		}
		rep.Usage = loop.Usage{Input: 1000 * (step + 1), Output: 10}
		return rep, nil
	})
	e, cat := newConsoleEnv(t, db, port, nil, mkRole("parent", "Read", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 4, Role: "parent", Title: "透视", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)

	meta, err := e.h.SessionMeta(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	real := port.last("parent")
	if meta.SystemPrompt != strings.Join(real.System, "\n\n") || !strings.Contains(meta.SystemPrompt, "ROLE:parent") {
		t.Fatalf("系统提示词是真实运行的那一份:\n%s\n---\n%s", meta.SystemPrompt, strings.Join(real.System, "\n\n"))
	}
	var names, realNames []string
	for i, spec := range meta.Tools {
		names = append(names, spec.Name)
		if spec.Description != real.Tools[i].Description || string(spec.Schema) != string(real.Tools[i].Schema) {
			t.Errorf("工具 %s 的说明与 schema 要和真实运行的一致", spec.Name)
		}
		if spec.ReadOnly != (spec.Name == "Read") && spec.Name != "SessionSpawn" && spec.Name != "SendMessage" {
			t.Errorf("read_only 标错了: %s", spec.Name)
		}
	}
	for _, spec := range real.Tools {
		realNames = append(realNames, spec.Name)
	}
	if strings.Join(names, ",") != strings.Join(realNames, ",") || len(names) < 4 {
		t.Fatalf("工具集: %v vs 真实 %v", names, realNames)
	}
	if meta.SessionID != s.ID || meta.Role != "parent" || meta.Title != "透视" {
		t.Fatalf("基本信息: %+v", meta)
	}
	if tc := meta.ToolCalls; len(tc) != 1 || tc[0].Name != "Read" || tc[0].Calls != 2 || tc[0].OK != 1 || tc[0].Errors != 1 {
		t.Fatalf("调用统计: %+v", tc)
	}
	if u := meta.Usage; u.Requests != 2 || u.InputTokens != 3000 || u.ContextTokens != 2010 || u.Model != "m-default" {
		t.Fatalf("用量: %+v", u)
	}
	if rt := meta.Runtime; rt.Status != session.Stopped || !rt.FollowsDefault || rt.Workdir != "/tmp/ocellus-test-ws" || rt.Environment != "" {
		t.Fatalf("运行时信息: %+v", rt)
	}

	// 现算: 换了模型反映在下一次透视里, 系统提示不变.
	if err := e.h.SetModel(ctx, s.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	again, _ := e.h.SessionMeta(ctx, s.ID)
	if again.Usage.Model != "m2" || again.Runtime.FollowsDefault || again.SystemPrompt != meta.SystemPrompt {
		t.Fatalf("透视按当前的状态现算: %+v\n%s", again.Runtime, again.SystemPrompt)
	}

	// Role 已经不存在: 没有提示词与工具集, 其余照给.
	cat.remove("parent")
	gone, err := e.h.SessionMeta(ctx, s.ID)
	if err != nil || gone.SystemPrompt != "" || len(gone.Tools) != 0 || len(gone.ToolCalls) != 1 || gone.ToolCalls[0].Calls != 2 {
		t.Fatalf("Role 不存在: %+v %v", gone, err)
	}
	if _, err := e.h.SessionMeta(ctx, 999999); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
}

// 改标题与归档只限顶层会话; 标题去首尾空白, 不能为空; 归档只影响列表: 状态不变, 归档的会话照常接收输入, 取消归档回到原样.
func TestRenameAndArchiveAreForTopLevelSessionsAndLeaveTheStateAlone(t *testing.T) {
	db := openDB(t)
	e, _ := newConsoleEnv(t, db, newModelsPort(nil), nil, mkRole("worker"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &s.ID, Depth: 1, Role: "worker", Title: "子", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	before := mustSession(t, e, s.ID)

	if err := e.h.Rename(ctx, s.ID, "  新标题 \n"); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e, s.ID); got.Title != "新标题" || got.Status != before.Status || got.EndReason != before.EndReason {
		t.Fatalf("去首尾空白, 状态不变: %+v", got)
	}
	for _, bad := range []string{"", "   ", "\t\n"} {
		if err := e.h.Rename(ctx, s.ID, bad); !errors.Is(err, ErrEmptyTitle) {
			t.Errorf("标题 %q 应被拒绝: %v", bad, err)
		}
	}
	if got := mustSession(t, e, s.ID); got.Title != "新标题" {
		t.Fatalf("被拒绝的不改标题: %q", got.Title)
	}
	if err := e.h.Rename(ctx, child.ID, "改子会话"); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不能改标题: %v", err)
	}
	if err := e.h.SetArchived(ctx, child.ID, true); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不能归档: %v", err)
	}
	if got := mustSession(t, e, child.ID); got.Title != "子" || got.ArchivedAt != nil {
		t.Fatalf("子会话原样: %+v", got)
	}
	if err := e.h.Rename(ctx, 999999, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
	if err := e.h.SetArchived(ctx, 999999, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}

	// 归档: 记下归档时间, 再归档保持原来的; 不改状态与活动时间.
	if got := mustSession(t, e, s.ID); got.ArchivedAt != nil {
		t.Fatalf("没归档过: %v", got.ArchivedAt)
	}
	renamed := mustSession(t, e, s.ID)
	if err := e.h.SetArchived(ctx, s.ID, true); err != nil {
		t.Fatal(err)
	}
	archived := mustSession(t, e, s.ID)
	if archived.ArchivedAt == nil || archived.Status != before.Status || !archived.UpdatedAt.Equal(renamed.UpdatedAt) {
		t.Fatalf("归档只记归档时间: %+v", archived)
	}
	if err := e.h.SetArchived(ctx, s.ID, true); err != nil {
		t.Fatal(err)
	}
	if again := mustSession(t, e, s.ID); !again.ArchivedAt.Equal(*archived.ArchivedAt) {
		t.Fatalf("已经归档的再归档保持原来的时间: %v -> %v", archived.ArchivedAt, again.ArchivedAt)
	}
	raw, _ := json.Marshal(archived)
	if !strings.Contains(string(raw), `"archived_at"`) {
		t.Fatalf("JSON 里有 archived_at: %s", raw)
	}
	if unarchived, _ := json.Marshal(before); strings.Contains(string(unarchived), "archived_at") {
		t.Fatalf("没归档的不输出 archived_at: %s", unarchived)
	}

	// 归档的会话照常接收输入, 跑完一轮.
	send(t, e, s.ID, "again")
	e.waitRoundsDone(t, s.ID, 2)
	if got := mustSession(t, e, s.ID); got.ArchivedAt == nil || got.EndReason != "natural" {
		t.Fatalf("归档的会话照常跑: %+v", got)
	}
	// 在列表里照常出现 (列表不按归档过滤).
	list, _ := e.h.Sessions(ctx, store.ListFilter{WorkspaceID: 1, TopLevel: true})
	if len(list) != 1 || list[0].ArchivedAt == nil {
		t.Fatalf("归档的会话仍在列表里: %+v", list)
	}

	if err := e.h.SetArchived(ctx, s.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e, s.ID); got.ArchivedAt != nil {
		t.Fatalf("取消归档: %v", got.ArchivedAt)
	}
}

// 供应商页的批量应用: 所有顶层会话的模型设成它 (下一轮生效), 子会话不动; 模型必须存在.
func TestApplyModelSetsEveryTopLevelSessionAndLeavesChildrenAlone(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(nil)
	e, _ := newConsoleEnv(t, db, port, nil, mkRole("worker"))
	ctx := context.Background()
	mk := func(workspace int64) *session.Session {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: workspace, Role: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := mk(1), mk(2)
	if err := e.h.SetModel(ctx, b.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &a.ID, Depth: 1, Role: "worker", Model: "m2", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}

	for _, bad := range []string{"", "  ", "nope"} {
		if _, err := e.h.ApplyModel(ctx, bad); !errors.Is(err, ErrNoSuchModel) {
			t.Errorf("模型 %q 应被拒绝: %v", bad, err)
		}
	}
	if got := mustSession(t, e, a.ID); got.Model != "" {
		t.Fatalf("被拒绝的不改会话: %q", got.Model)
	}
	n, err := e.h.ApplyModel(ctx, "m1")
	if err != nil || n != 2 {
		t.Fatalf("改了 %d 个顶层会话: %v", n, err)
	}
	for _, id := range []int64{a.ID, b.ID} {
		if got := mustSession(t, e, id); got.Model != "m1" {
			t.Fatalf("顶层会话 #%d 的模型: %q", id, got.Model)
		}
	}
	if got := mustSession(t, e, child.ID); got.Model != "m2" {
		t.Fatalf("子会话不动: %q", got.Model)
	}
	// 下一轮生效.
	send(t, e, a.ID, "go")
	e.waitRoundsDone(t, a.ID, 1)
	if got := port.modelsOf("worker"); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("下一轮用批量应用的模型: %v", got)
	}
}

// 翻页读历史: seq 小于 before 的最近 limit 条 (升序), before 小于 0 取最近的 limit 条; 边界上不丢不重.
func TestHistoryBeforePagesBackwardsFromTheNewest(t *testing.T) {
	db := openDB(t)
	e, _ := newConsoleEnv(t, db, newModelsPort(nil), nil, mkRole("worker"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	other, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker"})
	for _, id := range []int64{s.ID, other.ID} {
		for seq := 0; seq < 25; seq++ {
			role := "user"
			if seq%2 == 1 {
				role = "assistant"
			}
			if err := e.st.AppendMessage(ctx, &session.Message{SessionID: id, Seq: seq, Role: role, Parts: json.RawMessage(`[{"type":"text","text":"x"}]`)}); err != nil {
				t.Fatal(err)
			}
		}
	}
	seqs := func(before, limit int) []int {
		t.Helper()
		msgs, err := e.h.HistoryBefore(ctx, s.ID, before, limit)
		if err != nil {
			t.Fatal(err)
		}
		out := []int{}
		for _, m := range msgs {
			if m.SessionID != s.ID {
				t.Fatalf("别的会话的消息: %+v", m)
			}
			out = append(out, m.Seq)
		}
		return out
	}
	rng := func(from, to int) []int { // [from, to)
		out := []int{}
		for i := from; i < to; i++ {
			out = append(out, i)
		}
		return out
	}
	eq := func(what string, got, want []int) {
		t.Helper()
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: %v, 想要 %v", what, got, want)
		}
	}
	eq("不设上界取最近 10 条", seqs(-1, 10), rng(15, 25))
	eq("before=15 再往前 10 条", seqs(15, 10), rng(5, 15))
	eq("before=5 剩下 5 条, 不足一页", seqs(5, 10), rng(0, 5))
	eq("before=0 前面没有了", seqs(0, 10), nil)
	eq("before=1 只有 seq 0", seqs(1, 10), rng(0, 1))
	eq("before 在末尾之后等于取最近的", seqs(100, 10), rng(15, 25))
	eq("before=25 (刚好是末尾 +1)", seqs(25, 3), rng(22, 25))
	eq("limit 比历史多: 全部", seqs(-1, 200), rng(0, 25))
	eq("limit 缺省 (200)", seqs(-1, 0), rng(0, 25))
	eq("limit 太大回到缺省", seqs(-1, 5000), rng(0, 25))
	// 一页一页翻到头, 不丢不重.
	var all []int
	cursor := -1
	for pages := 0; pages < 10; pages++ {
		page := seqs(cursor, 7)
		if len(page) == 0 {
			break
		}
		all = append(rng(0, 0), append(page, all...)...)
		cursor = page[0]
	}
	eq("翻页拼回完整历史", all, rng(0, 25))
	if _, err := e.h.HistoryBefore(ctx, 999999, -1, 10); !errors.Is(err, ErrNotFound) {
		t.Fatalf("会话不存在: %v", err)
	}
}

// deltaPort 同 modelsPort, 回复之前先流出一段增量 (同真实的模型端口).
type deltaPort struct{ *modelsPort }

func (d deltaPort) Stream(ctx context.Context, req loop.Request, onEvent func(loop.Event) error) (loop.Reply, error) {
	if err := onEvent(loop.Event{Kind: "text", Text: "o"}); err != nil {
		return loop.Reply{}, err
	}
	return d.modelsPort.Stream(ctx, req, onEvent)
}

// Complete 是一次单轮调用: 提示词是唯一一条 user 消息, 不开思考, 返回回复里的文字; 流式的增量不交给谁, 端口照常流出也不出错.
// 模型是会话下一轮的模型 (设了的, 否则 Role 声明的, 没声明用全局默认), 不属于会话的调用用全局默认. 每次调用记一条用量, 种类, 工作空间, Role 与会话对得上.
// 解析不出模型报 ErrNoModel, 不调模型也不记用量.
func TestCompleteChoosesOneModelAndRecordsUsageOfItsKind(t *testing.T) {
	db := openDB(t)
	port := newModelsPort(nil)
	e, _ := newConsoleEnv(t, db, deltaPort{port}, nil,
		&role.Role{Name: "chat", Prompt: "ROLE:chat", Model: "m2"}, mkRole("plain"), &role.Role{Name: "gone", Prompt: "ROLE:gone", Model: "m9"})
	ctx := context.Background()
	newSession := func(workspaceID int64, roleName string) int64 {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: workspaceID, Role: roleName})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	set, chat, plain, gone := newSession(5, "chat"), newSession(4, "chat"), newSession(4, "plain"), newSession(4, "gone")
	if err := e.h.SetModel(ctx, set, "m1"); err != nil {
		t.Fatal(err)
	}
	type row struct {
		Session, Workspace int64
		Role, Model, Kind  string
		Input              int
	}
	// 输出上限只在关得掉思考的模型 (m1) 上生效: 关不掉时思考会吃光这份预算.
	for _, c := range []struct {
		in        Completion
		model     string
		maxOutput int
		usage     row
	}{
		{Completion{SessionID: set, Kind: UsageTitle, System: "sys", Prompt: "拟稿", MaxOutput: 128}, "m1", 128, row{set, 5, "chat", "m1", UsageTitle, 100}},
		{Completion{SessionID: chat, Kind: "caller", Prompt: "拟稿", MaxOutput: 128}, "m2", 0, row{chat, 4, "chat", "m2", "caller", 100}},
		{Completion{SessionID: plain, Kind: "caller", Prompt: "拟稿"}, "m-default", 0, row{plain, 4, "plain", "m-default", "caller", 100}},
		{Completion{WorkspaceID: 7, Role: "host", Kind: "caller", Prompt: "拟稿"}, "m-default", 0, row{0, 7, "host", "m-default", "caller", 100}},
	} {
		before := len(port.calls)
		if out, err := e.h.Complete(ctx, c.in); err != nil || out != "ok" {
			t.Fatalf("%+v: %q, %v", c.in, out, err)
		}
		got := port.calls[before:]
		if len(got) != 1 || got[0].Model != c.model || got[0].Thinking != "disabled" || got[0].MaxOutput != c.maxOutput || len(got[0].Tools) != 0 ||
			strings.Join(got[0].System, "|") != c.in.System {
			t.Fatalf("%+v: 模型调用 %+v", c.in, got)
		}
		var u row
		if err := db.QueryRow(`SELECT session_id, workspace_id, role, model, kind, input FROM agent_usage ORDER BY id DESC LIMIT 1`).
			Scan(&u.Session, &u.Workspace, &u.Role, &u.Model, &u.Kind, &u.Input); err != nil || u != c.usage {
			t.Fatalf("%+v: 用量 %+v, %v", c.in, u, err)
		}
	}
	calls := len(port.calls)
	if _, err := e.h.Complete(ctx, Completion{SessionID: gone, Kind: "caller", Prompt: "拟稿"}); !errors.Is(err, ErrNoModel) || len(port.calls) != calls {
		t.Fatalf("解析不出模型: %v, 调了 %d 次模型", err, len(port.calls)-calls)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_usage`); n != 4 {
		t.Fatalf("用量 %d 条", n)
	}
}
