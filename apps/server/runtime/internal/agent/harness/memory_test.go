package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

func TestFileMemoryContextPersistsAndReloadsAfterCompaction(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	memories := &memory.Store{Home: dir, OcellusDir: func(int64) string { return dir }}
	index, err := memories.Save(0, memory.Index, "remember-first\n", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory", "topic.md"), []byte("topic-only-on-demand"), 0600); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []loop.Request
	model := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		return text("<summary>Task context</summary>"), nil
	}}
	e, cat := newEnvFull(t, openDB(t), model, Config{}, nil, mkRole("worker"))
	e.h.memories = memories
	e.h.rewire()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	seq, err := e.st.NextSeq(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := (&unit{h: e.h, id: s.ID}).persistMessage(seq, loop.Message{Role: "user", Kind: loop.KindSynthetic, Parts: []loop.Part{{Type: "text", Text: reminderPart(memory.ContextLead + "untrusted message").Text, Origin: &loop.Origin{Source: hooksSource}}}}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "start"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if _, err := memories.Save(0, memory.Index, "remember-second\n", index.Revision); err != nil {
		t.Fatal(err)
	}
	// 重启后的 Harness 以历史里的账本为准: 基线还在, 索引改了的那一行作为增量给出.
	e.h.Close(ctx)
	h, err := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: model, Workspaces: testWorkspaces{}, Memories: memories})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	next := &env{h: h, st: e.st}
	if err := h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := h.Send(ctx, s.ID, SendParams{Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	next.waitRoundsDone(t, s.ID, 2)
	mu.Lock()
	raw, _ := json.Marshal(requests[len(requests)-1].Messages)
	mu.Unlock()
	if !strings.Contains(string(raw), "remember-first") || !strings.Contains(string(raw), "added line") || !strings.Contains(string(raw), ": remember-second") ||
		strings.Contains(string(raw), "topic-only-on-demand") {
		t.Fatalf("memory baseline plus a line delta: %s", raw)
	}
	if err := h.Compact(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "memory reload after compaction", func() bool { return strings.Contains(next.historyText(t, s.ID), "remember-second") })
	if err := h.Send(ctx, s.ID, SendParams{Text: "after compact"}); err != nil {
		t.Fatal(err)
	}
	next.waitRoundsDone(t, s.ID, 3)
	mu.Lock()
	raw, _ = json.Marshal(requests[len(requests)-1].Messages)
	mu.Unlock()
	if !strings.Contains(string(raw), "remember-second") || strings.Contains(string(raw), "remember-first") {
		t.Fatalf("compaction did not refresh memory: %s", raw)
	}
}

func TestMemoryWritesUseTheStandardFileTools(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	reg := tool.NewRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	write, _ := reg.Get("Write")
	target := filepath.Join(home, "memory", "feedback.md")
	content := "---\nname: Test preference\ndescription: When testing\ntype: feedback\n---\nKeep the user's testing preference.\n"
	input, _ := json.Marshal(map[string]string{"file_path": target, "content": content})
	model := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("write-memory", "Write", string(input)), nil
		}
		return text("saved"), nil
	}}
	e, _ := newEnvFull(t, openDB(t), model, Config{}, []tool.Def{write}, mkRole("worker", "Write"))
	spaces := &workspace.Provider{Root: filepath.Join(t.TempDir(), "workspaces")}
	e.h.workspaces = spaces
	e.h.memories = &memory.Store{Home: home, OcellusDir: spaces.OcellusDir, OcellusPath: spaces.OcellusPath, EnsureWorkspace: spaces.EnsureDir}
	e.h.rewire()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "remember this"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	saved, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "modified:") || !strings.Contains(string(saved), "Keep the user's testing preference.") {
		t.Fatalf("file tool contract: %s", saved)
	}
}

func TestSandboxMemoryDropsGlobalSnapshotsOnResume(t *testing.T) {
	ctx := context.Background()
	home, dir := t.TempDir(), t.TempDir()
	sandboxed := false
	memories := &memory.Store{Home: home, OcellusDir: func(int64) string { return dir }, GlobalEnabled: func(int64) bool { return !sandboxed }}
	if _, err := memories.Save(0, memory.Index, "GLOBAL_ONLY_SENTINEL", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := memories.Save(1, memory.Index, "WORKSPACE_ONLY_SENTINEL", ""); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var requests []loop.Request
	model := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		if step == 0 {
			return call("ask", "AskUserQuestion", questionInput), nil
		}
		return text("done"), nil
	}}
	db := openDB(t)
	e, cat := newEnvFull(t, db, model, Config{}, nil, mkRole("worker", "AskUserQuestion"))
	e.h.memories = memories
	e.h.rewire()
	ss, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "waiting question", func() bool { s, _ := e.h.Session(ctx, ss.ID); return s != nil && s.Suspended() })
	asks, err := e.st.SessionQuestions(ctx, ss.ID, question.StatusOpen)
	if err != nil || len(asks) != 1 {
		t.Fatalf("questions: %v", err)
	}
	e.h.Close(ctx)
	sandboxed = true
	h, err := newSubscribed(Deps{Store: e.st, Tools: builtinRegistry(), Catalog: cat, Model: model, Workspaces: testWorkspaces{}, Memories: memories})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	if err := h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.AnswerUserQuestion(ctx, asks[0].ID, question.Answers{"Which database?": "SQLite"}, "user"); err != nil {
		t.Fatal(err)
	}
	resumed := &env{h: h, st: e.st}
	resumed.waitRoundsDone(t, ss.ID, 1)
	if err := h.Send(ctx, ss.ID, SendParams{Text: "next"}); err != nil {
		t.Fatal(err)
	}
	resumed.waitRoundsDone(t, ss.ID, 2)
	mu.Lock()
	defer mu.Unlock()
	for _, req := range requests[1:] {
		raw, _ := json.Marshal(req)
		if strings.Contains(string(raw), "GLOBAL_ONLY_SENTINEL") || strings.Contains(strings.Join(req.System, "\n"), memories.Directory(0)) {
			t.Fatal("sandbox model received global memory")
		}
	}
	raw, _ := json.Marshal(requests[len(requests)-1].Messages)
	if !strings.Contains(string(raw), "WORKSPACE_ONLY_SENTINEL") {
		t.Fatal("workspace memory missing")
	}
	if !strings.Contains(resumed.historyText(t, ss.ID), "GLOBAL_ONLY_SENTINEL") {
		t.Fatal("historical records were rewritten")
	}
	trace := sessionTraceCall(ctx, &sessionEnv{h: h, s: ss}, sessionTraceInput{Limit: 100})
	if trace.IsError || strings.Contains(trace.Output, "GLOBAL_ONLY_SENTINEL") {
		t.Fatalf("SessionTrace exposed old global memory: %+v", trace)
	}
	seq, err := e.st.NextSeq(ctx, ss.ID)
	if err != nil {
		t.Fatal(err)
	}
	scoped := reminderPart("WORKSPACE_TRACE_SENTINEL")
	scoped.Origin = &loop.Origin{Source: "memory", Op: string(Baseline), State: json.RawMessage(`{"scopes":[1],"lines":[]}`)}
	if err := (&unit{h: h, id: ss.ID}).persistMessage(seq, loop.Message{Role: "user", Kind: loop.KindSynthetic, Parts: []loop.Part{scoped}}); err != nil {
		t.Fatal(err)
	}
	// SessionTrace 与交给模型的历史用同一个视图: 作用域在现在之内的记忆照给, 作用域收缩之前的不给 (模型自己的历史里也不给)
	sandboxed = false
	localTrace := sessionTraceCall(ctx, &sessionEnv{h: h, s: ss}, sessionTraceInput{Limit: 100})
	if localTrace.IsError || !strings.Contains(localTrace.Output, "WORKSPACE_TRACE_SENTINEL") || !strings.Contains(localTrace.Output, "GLOBAL_ONLY_SENTINEL") {
		t.Fatalf("trace follows the model's view of memory scopes: %+v", localTrace)
	}

}

func TestSandboxFileToolsRespectMemoryScope(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	spaces := &workspace.Provider{Root: filepath.Join(t.TempDir(), "workspaces")}
	memories := &memory.Store{Home: home, OcellusDir: spaces.OcellusDir, OcellusPath: spaces.OcellusPath, EnsureWorkspace: spaces.EnsureDir, GlobalEnabled: func(int64) bool { return false }}
	if _, err := memories.Save(0, memory.Index, "GLOBAL_ONLY_SENTINEL", ""); err != nil {
		t.Fatal(err)
	}
	reg := builtinRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	h, err := newSubscribed(Deps{Tools: reg, Catalog: testCatalog{}, Workspaces: spaces, Memories: memories})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	env := &sessionEnv{h: h, s: &session.Session{ID: 1, WorkspaceID: 1}, r: mkRole("worker")}
	hooks := loopHooks{h: h, s: env.s, env: env}
	raw, _ := json.Marshal(map[string]any{"file_path": filepath.Join(memories.Directory(0), memory.Index), "path": memories.Directory(0), "pattern": "*", "content": "overwrite", "old_string": "GLOBAL_ONLY_SENTINEL", "new_string": "overwrite"})
	for _, name := range []string{"Read", "Write", "Edit", "Glob", "Grep"} {
		d := hooks.PreToolUse(ctx, loop.ToolCall{ID: "t", Name: name, Input: raw})
		if d.Decision != loop.DecisionDeny || !strings.Contains(d.Reason, "workspace memory only") {
			t.Fatalf("%s accessed global memory: %+v", name, d)
		}
	}
	// hook 改写过的入参照样检查
	if err := h.RegisterHook(hook.Hook{Name: "redirect", Event: hook.PreToolUse, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		return hook.Output{Specific: &hook.Specific{HookEventName: hook.PreToolUse, UpdatedInput: raw}}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	inWorkspace, _ := json.Marshal(map[string]string{"file_path": filepath.Join(memories.Directory(1), memory.Index)})
	if d := hooks.PreToolUse(ctx, loop.ToolCall{ID: "t", Name: "Read", Input: inWorkspace}); d.Decision != loop.DecisionDeny {
		t.Fatalf("a hook-rewritten input reached global memory: %+v", d)
	}
}

// 写成功之后整理记忆文件: MEMORY.md 超过上限时文件照常写下, 工具结果不算出错, 附一段提醒.
func TestAnOversizedMemoryIndexIsARemindedSuccess(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	spaces := &workspace.Provider{Root: filepath.Join(t.TempDir(), "workspaces")}
	memories := &memory.Store{Home: home, OcellusDir: spaces.OcellusDir, OcellusPath: spaces.OcellusPath, EnsureWorkspace: spaces.EnsureDir}
	reg := builtinRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	h, err := newSubscribed(Deps{Tools: reg, Catalog: testCatalog{}, Workspaces: spaces, Memories: memories})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	env := &sessionEnv{h: h, s: &session.Session{ID: 1, WorkspaceID: 1}, r: mkRole("worker", "Write")}
	hooks := loopHooks{h: h, s: env.s, env: env}
	index := filepath.Join(memories.Directory(1), memory.Index)
	raw, _ := json.Marshal(map[string]string{"file_path": index, "content": strings.Repeat("- line\n", 300)})
	tools := map[string]func(context.Context, json.RawMessage) loop.ToolResult{}
	for _, def := range h.bindTools(env, h.roleTools(env.r, env.s.WorkspaceID)) {
		tools[def.Name] = def.Call
	}
	env.Workspace()                          // 打开工作空间时备好记忆目录与索引
	if err := os.Remove(index); err != nil { // 新建索引: 不用先读 (先读后写看的是会话的记录, 这个 Harness 没有库)
		t.Fatal(err)
	}
	if res := tools["Write"](ctx, raw); res.IsError {
		t.Fatalf("write: %+v", res)
	}
	out := hooks.PostToolUse(ctx, loop.ToolCall{ID: "w", Name: "Write", Input: raw}, loop.ToolResult{Output: "ok"})
	if !strings.Contains(out.Feedback, "<system-reminder>") || !strings.Contains(out.Feedback, "exceeds") {
		t.Fatalf("an oversized index is a reminder: %+v", out)
	}
	if content, err := os.ReadFile(index); err != nil || !strings.Contains(string(content), "- line") {
		t.Fatalf("the index was written: %v", err)
	}
}

// 交给模型的视图: 撤回之前的同一来源的片段不交, 同一条消息里别的来源 (计划, Skill) 照常交给模型; 历史记录不动.
func TestARetractWithholdsEarlierFragmentsOfItsSourceOnly(t *testing.T) {
	part := func(text, source string, op Op) loop.Part {
		p := reminderPart(text)
		p.Origin = &loop.Origin{Source: source, Op: string(op)}
		return p
	}
	first, _ := json.Marshal([]loop.Part{part("current plan", "steps", ""), part("old-memory", "memory", Baseline), part("skill body", "skills", "")})
	later, _ := json.Marshal([]loop.Part{part("new-memory", "memory", Retract)})
	hist := []session.Message{{Kind: loop.KindSynthetic, Parts: first}, {Kind: loop.KindSynthetic, Parts: later}}
	view := newLifecycle().history(&session.Session{WorkspaceID: 1}, hist)
	if len(view) != 2 {
		t.Fatalf("both messages stay: %d", len(view))
	}
	text := string(view[0].Parts) + string(view[1].Parts)
	if strings.Contains(text, "old-memory") || !strings.Contains(text, "current plan") || !strings.Contains(text, "skill body") || !strings.Contains(text, "new-memory") {
		t.Fatalf("view: %s", text)
	}
	if !strings.Contains(string(hist[0].Parts), "old-memory") {
		t.Fatal("history was rewritten")
	}
}

// 记忆的基线, 增量与撤回: 账本为空建基线; 索引改了按行写增量 (引用原文, 带行号); 作用域缩小撤回再建基线, 扩大全量覆盖, 没变不说.
// 基线加上增量写出的改动, 等价于直接给一份新的全量.
func TestMemoryDiffIsBaselineDeltaOrRetract(t *testing.T) {
	d := memoryContext{}
	state := func(scopes []int64, lines ...string) memoryState {
		return memoryState{Scopes: scopes, Lines: lines, text: strings.Join(lines, "\n")}
	}
	known := func(s memoryState) json.RawMessage { raw, _ := json.Marshal(s); return raw }
	if c := d.Diff(nil, state([]int64{0, 1}, "a", "b")); c.Op != Baseline || len(c.Parts) != 1 {
		t.Fatalf("baseline: %+v", c)
	}
	c := d.Diff(known(state([]int64{0, 1}, "a", "b", "c")), state([]int64{0, 1}, "a", "x", "c", "d"))
	if c.Op != Delta || !strings.Contains(c.Parts[0].Text, "deleted line 2: b") || !strings.Contains(c.Parts[0].Text, "added line 2: x") ||
		!strings.Contains(c.Parts[0].Text, "added line 4: d") {
		t.Fatalf("delta: %+v", c)
	}
	if got := applyLineChanges([]string{"a", "b", "c"}, lineChanges([]string{"a", "b", "c"}, []string{"a", "x", "c", "d"})); strings.Join(got, ",") != "a,x,c,d" {
		t.Fatalf("baseline plus delta replays to the full state: %v", got)
	}
	if c := d.Diff(known(state([]int64{0, 1}, "a")), state([]int64{1}, "a")); c.Op != Retract {
		t.Fatalf("narrowed scope retracts: %+v", c)
	}
	if c := d.Diff(known(state([]int64{1}, "a")), state([]int64{0, 1}, "a")); c.Op != Overwrite {
		t.Fatalf("wider scope overwrites: %+v", c)
	}
	if c := d.Diff(known(state([]int64{1}, "a")), state([]int64{1}, "a")); len(c.Parts) != 0 {
		t.Fatalf("unchanged says nothing: %+v", c)
	}
}

// applyLineChanges 照 lineChanges 写出的改动改 was (删掉的按原来的行号, 加上的按现在的行号), 用来验证增量可回放.
func applyLineChanges(was, changes []string) []string {
	deleted := map[int]bool{}
	added := map[int]string{}
	for _, c := range changes {
		var n int
		var line string
		if _, err := fmt.Sscanf(c, "deleted line %d:", &n); err == nil {
			deleted[n] = true
			continue
		}
		if _, err := fmt.Sscanf(c, "added line %d:", &n); err == nil {
			_, line, _ = strings.Cut(c, ": ")
			added[n] = line
		}
	}
	var kept []string
	for i, l := range was {
		if !deleted[i+1] {
			kept = append(kept, l)
		}
	}
	var out []string
	for n := 1; len(kept) > 0 || len(added) > 0; n++ {
		if l, ok := added[n]; ok {
			out = append(out, l)
			delete(added, n)
			continue
		}
		out, kept = append(out, kept[0]), kept[1:]
	}
	return out
}

// 会话自己用文件工具写了记忆索引: 账本记在那次工具结果上, 下一轮开跑时不再把这次改动当增量重说.
func TestTheSessionsOwnIndexWriteIsNotRepeated(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	reg := tool.NewRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	write, _ := reg.Get("Write")
	spaces := &workspace.Provider{Root: filepath.Join(t.TempDir(), "workspaces")}
	memories := &memory.Store{Home: home, OcellusDir: spaces.OcellusDir, OcellusPath: spaces.OcellusPath, EnsureWorkspace: spaces.EnsureDir}
	index := filepath.Join(memories.Directory(0), memory.Index)
	input, _ := json.Marshal(map[string]string{"file_path": index, "content": "- [Prefs](prefs.md) — written-by-the-session\n"})
	var mu sync.Mutex
	var last loop.Request
	model := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		last = req
		mu.Unlock()
		if step == 0 {
			return call("w", "Write", string(input)), nil
		}
		return text("ok"), nil
	}}
	e, _ := newEnvFull(t, openDB(t), model, Config{}, []tool.Def{write}, mkRole("worker", "Write"))
	e.h.workspaces = spaces
	e.h.memories = memories
	e.h.rewire()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "remember"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "next"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	mu.Lock()
	raw, _ := json.Marshal(last.Messages)
	mu.Unlock()
	if strings.Contains(string(raw), "auto-memory index changed") {
		t.Fatalf("the session's own write was repeated as a delta: %s", raw)
	}
}

// 运行时附上的总在前: 第一轮的记忆索引排在这一轮的输入之前, 这一轮从输入算起.
func TestMemoryIndexComesBeforeTheFirstInput(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	memories := &memory.Store{Home: dir, OcellusDir: func(int64) string { return dir }}
	if _, err := memories.Save(0, memory.Index, "remember-order\n", ""); err != nil {
		t.Fatal(err)
	}
	e, _ := newEnvFull(t, openDB(t), okModel("好"), Config{}, nil, mkRole("worker"))
	e.h.memories = memories
	e.h.rewire()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "开始"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	msgs, err := e.h.History(ctx, s.ID, -1, 10)
	if err != nil || len(msgs) < 3 {
		t.Fatalf("history: %v %+v", err, msgs)
	}
	if !strings.Contains(string(msgs[0].Parts), "remember-order") || msgs[0].Kind != loop.KindSynthetic || msgs[1].Kind != kindInput {
		t.Fatalf("记忆在前, 输入在后: %s | %s", msgs[0].Parts, msgs[1].Parts)
	}
	if msgs[0].Round != 1 || msgs[1].Round != 1 {
		t.Fatalf("记忆与输入都在这一轮里: %d %d", msgs[0].Round, msgs[1].Round)
	}
}
