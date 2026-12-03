package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 领域 tools: 请求里的 tools 就是基线, 账本为空时只记账不说; 新增与移除写增量 (措辞同 Claude Code), 没变不说.
// 可回放: 基线的清单照增量加上新增的, 去掉移除的, 等于现在的清单.
func TestToolsDomainBaselineIsTheToolListThenDeltas(t *testing.T) {
	d := toolsContext{}
	was := []string{"Read", "Bash", "mcp__srv__echo"}
	if c := d.Diff(nil, was); c.Op != Baseline || len(c.Parts) != 0 {
		t.Fatalf("the baseline only records the list the request's tools carry: %+v", c)
	}
	known, _ := json.Marshal(was)
	if c := d.Diff(known, slices.Clone(was)); c.Op != "" || len(c.Parts) != 0 {
		t.Fatalf("an unchanged tool set says nothing: %+v", c)
	}
	now := []string{"Read", "Probe", "Bash", "Skill"}
	c := d.Diff(known, now)
	got, _ := reminderText(c.Parts[0].Text)
	want := "The following tools are now available:\nProbe\nSkill\n\n" +
		"The following tools are no longer available in this session. Do not call them:\nmcp__srv__echo"
	if c.Op != Delta || got != want {
		t.Fatalf("delta %q, want %q", got, want)
	}
	replayed := slices.Clone(was)
	for _, section := range strings.Split(got, "\n\n") {
		head, names, _ := strings.Cut(section, "\n")
		for _, n := range strings.Split(names, "\n") {
			if strings.Contains(head, "now available") {
				replayed = append(replayed, n)
			} else {
				replayed = slices.DeleteFunc(replayed, func(x string) bool { return x == n })
			}
		}
	}
	slices.Sort(replayed)
	sorted := slices.Sorted(slices.Values(now))
	if !slices.Equal(replayed, sorted) {
		t.Fatalf("baseline plus the delta replays to %v, want %v", replayed, sorted)
	}
}

// 工具集合在会话之间变了 (Role 的工具改了, 插件的工具没了): 下一轮开跑时模型收到一次增量, 之后不再重说; 第一轮与压缩之后只记账,
// 不复述请求里已有的清单. 账本记在历史里, 换一个 Harness (重启) 照样以它为准. 透视里看得到 tools 的每一笔与它现在记着的清单.
func TestToolSetChangesReachTheModelOnceAcrossRestarts(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var requests []loop.Request
	model := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		mu.Lock()
		requests = append(requests, req)
		mu.Unlock()
		return text("<summary>Task context</summary>"), nil
	}}
	last := func() string {
		mu.Lock()
		defer mu.Unlock()
		raw, _ := json.Marshal(requests[len(requests)-1].Messages)
		return string(raw)
	}
	probe := tool.Def{Name: "Probe", Description: "probe", ReadOnly: true,
		Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("ok") }}
	worker := mkRole("worker", "Read")
	db := openDB(t)
	e, cat := newEnvFull(t, db, model, Config{}, []tool.Def{probe}, worker)
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker", Input: "start"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if got := last(); strings.Contains(got, "tools are now available") || strings.Contains(got, `"ledger"`) {
		t.Fatalf("the first round only records the tool set: %s", got)
	}
	if !slices.Contains(ledgerTools(t, e, s.ID), "Read") {
		t.Fatal("the first round records the tool set in the ledger")
	}

	restart := func(reg *tool.Registry) *env {
		t.Helper()
		e.h.Close(ctx)
		h, err := newSubscribed(Deps{Store: e.st, Tools: reg, Catalog: cat, Model: model, Workspaces: testWorkspaces{}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { h.Close(ctx) })
		if err := h.Recover(ctx, nil); err != nil {
			t.Fatal(err)
		}
		e = &env{h: h, st: e.st}
		return e
	}
	round := func(text string, n int) string {
		t.Helper()
		if err := e.h.Send(ctx, s.ID, SendParams{Text: text}); err != nil {
			t.Fatal(err)
		}
		e.waitRoundsDone(t, s.ID, n)
		return last()
	}
	registry := func(extra ...tool.Def) *tool.Registry {
		reg := builtinRegistry()
		for _, d := range append(extra, tool.Def{Name: "Read", Description: "read", ReadOnly: true, Call: probe.Call}) {
			if err := reg.Register(d); err != nil {
				t.Fatal(err)
			}
		}
		return reg
	}
	worker.Tools = []string{"Read", "Probe"} // Role 的工具改了
	restart(registry(probe))
	if got := round("second", 2); strings.Count(got, `The following tools are now available:\nProbe`) != 1 {
		t.Fatalf("an added tool is told once: %s", got)
	}
	if got := round("third", 3); strings.Count(got, "now available") != 1 || strings.Contains(got, "no longer available") {
		t.Fatalf("an unchanged tool set is not told again: %s", got)
	}
	restart(registry()) // 提供 Probe 的插件卸了
	if got := round("fourth", 4); !strings.Contains(got, `The following tools are no longer available in this session. Do not call them:\nProbe`) {
		t.Fatalf("a removed tool is told: %s", got)
	}

	sc, err := e.h.SessionContext(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(sc.Sources, func(c ContextSource) bool { return c.Source == "tools" })
	if i < 0 {
		t.Fatalf("the inspection lists the tools source: %+v", sc.Sources)
	}
	tools := sc.Sources[i]
	var ops []string
	for _, f := range tools.Fragments {
		ops = append(ops, f.Op+"/"+f.Type)
	}
	if strings.Join(ops, ",") != "baseline/ledger,delta/text,delta/text" || len(tools.Fragments[0].Texts) != 0 ||
		!strings.HasPrefix(tools.Fragments[1].Texts[0], "<system-reminder>") {
		t.Fatalf("the tools fragments: %+v", tools.Fragments)
	}
	var state []string
	if json.Unmarshal(tools.State, &state) != nil || slices.Contains(state, "Probe") || !slices.Contains(state, "Read") {
		t.Fatalf("the ledger's current tool set: %s", tools.State)
	}

	// 压缩之后账本清空, 重新只记账: 下一轮不说.
	if err := e.h.Compact(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the tools baseline after compaction", func() bool {
		n, _, _ := compactionCount(t, db, s.ID)
		return n == 1 && ledgerTools(t, e, s.ID) != nil
	})
	if got := round("after compact", 5); strings.Contains(got, "now available") || strings.Contains(got, "no longer available") {
		t.Fatalf("after compaction the tool set is a silent baseline again: %s", got)
	}
}

// ledgerTools 是会话账本上 tools 记着的清单.
func ledgerTools(t *testing.T, e *env, id int64) []string {
	t.Helper()
	hist, err := e.st.MessagesForRun(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	_ = json.Unmarshal(ledgerOf(hist)["tools"], &names)
	return names
}

// 透视里的上下文: 每个来源一组, 按登记先后; 同一来源连着的片段是一份 (原文每段一项); 撤回之前的那份标为不再交给模型;
// 账本上现在记着的是最后一份的状态.
func TestSessionContextGroupsFragmentsBySource(t *testing.T) {
	ctx := context.Background()
	e, _ := newEnvFull(t, openDB(t), okModel("done"), Config{}, nil, mkRole("worker"))
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	part := func(text, source string, op Op, state string) loop.Part {
		p := reminderPart(text)
		p.Origin = &loop.Origin{Source: source, Op: string(op)}
		if state != "" {
			p.Origin.State = json.RawMessage(state)
		}
		return p
	}
	msgs := []loop.Message{
		{Role: "user", Kind: loop.KindSynthetic, Parts: []loop.Part{part("old-memory", "memory", Baseline, `{"hash":"a"}`), part("more", "memory", Baseline, "")}},
		{Role: "user", Kind: kindInput, Parts: []loop.Part{part("env", "environment", Baseline, `[{"key":"os","text":"Linux"}]`), {Type: "text", Text: "hi"}}},
		{Role: "user", Kind: loop.KindSynthetic, Parts: []loop.Part{part("new-memory", "memory", Retract, `{"hash":"b"}`)}},
	}
	for i, m := range msgs {
		if err := (&unit{h: e.h, id: s.ID}).persistMessage(i, m); err != nil {
			t.Fatal(err)
		}
	}
	sc, err := e.h.SessionContext(ctx, s.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(sc.Sources) != 2 || sc.Sources[0].Source != "environment" || sc.Sources[1].Source != "memory" {
		t.Fatalf("sources in registration order: %+v", sc.Sources)
	}
	mem := sc.Sources[1]
	if len(mem.Fragments) != 2 || len(mem.Fragments[0].Texts) != 2 || !mem.Fragments[0].Withheld || mem.Fragments[1].Withheld ||
		mem.Fragments[1].Op != "retract" || strings.ReplaceAll(string(mem.State), " ", "") != `{"hash":"b"}` {
		t.Fatalf("memory: %+v", mem)
	}
	if got, _ := reminderText(mem.Fragments[0].Texts[1]); got != "more" || !strings.HasPrefix(mem.Fragments[0].Texts[0], "<system-reminder>") {
		t.Fatalf("raw texts: %q", mem.Fragments[0].Texts)
	}
}
