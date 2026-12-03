package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// testScope 给工作空间 9 里 worker 的会话追加工具 Scoped (模拟装配方的作用域).
func testScope(_ context.Context, s *session.Session, r *role.Role) *role.Role {
	if s.WorkspaceID != 9 || r.Name != "worker" {
		return r
	}
	return role.WithTools(r, "Scoped")
}

// countSnapshot 是装配方给的快照类领域 (模拟): 工作空间 9 的会话看得到一个计数, 计数变了写增量.
type countSnapshot struct{ n *atomic.Int32 }

func (c countSnapshot) Now(_ context.Context, o *Occasion) (any, bool) {
	return int(c.n.Load()), o.Session.WorkspaceID == 9
}

func (countSnapshot) Diff(known json.RawMessage, now any) Contribution {
	var was int
	if known == nil || json.Unmarshal(known, &was) != nil {
		return Contribution{Parts: []loop.Part{Reminder(fmt.Sprintf("COUNT:%d", now))}, Op: Baseline}
	}
	if was == now.(int) {
		return Contribution{}
	}
	return Contribution{Parts: []loop.Part{Reminder(fmt.Sprintf("COUNT:%d->%d", was, now))}, Op: Delta}
}

// 作用域: 会话这一轮用的 Role 经装配方调整 —— 追加的工具这一轮能调用, 会话透视看到的也是调整后的; 系统提示不随作用域变;
// 目录里的 Role 不变, 作用域不调整的会话 (别的工作空间) 照旧.
func TestTheScopeAdjustsTheRoleOfEachRound(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	reg := builtinRegistry()
	var calls atomic.Int32
	if err := reg.Register(tool.Def{Name: "Scoped", Description: "只在作用域里", ReadOnly: true,
		Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { calls.Add(1); return tool.Text("ok") }}); err != nil {
		t.Fatal(err)
	}
	worker := mkRole("worker")
	var mu sync.Mutex
	var offered []string // 每次调模型时: 有没有 Scoped
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		scoped := slices.ContainsFunc(req.Tools, func(s loop.ToolSpec) bool { return s.Name == "Scoped" })
		mu.Lock()
		offered = append(offered, map[bool]string{true: "scoped", false: "plain"}[scoped])
		mu.Unlock()
		if scoped && step == 0 {
			return call("c1", "Scoped", `{}`), nil
		}
		return text("好"), nil
	}}
	h, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: testCatalog{"worker": worker}, Model: m, Workspaces: testWorkspaces{},
		Config: Config{StopExitWait: 2 * time.Second}, Scope: testScope})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	e := &env{h: h, st: st}

	in, err := h.CreateSession(ctx, CreateParams{WorkspaceID: 9, Role: "worker", Input: "做"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, in.ID, 1)
	out, err := h.CreateSession(ctx, CreateParams{WorkspaceID: 8, Role: "worker", Input: "做"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, out.ID, 1)
	mu.Lock()
	got := strings.Join(offered, " ")
	mu.Unlock()
	if got != "scoped scoped plain" || calls.Load() != 1 {
		t.Fatalf("每次调模型时的工具与提示: %s (Scoped 调了 %d 次)", got, calls.Load())
	}
	meta, err := h.SessionMeta(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(meta.Tools, func(s ToolSpec) bool { return s.Name == "Scoped" }) {
		t.Fatalf("会话透视看到调整后的 Role: %+v", meta.Tools)
	}
	if meta, _ := h.SessionMeta(ctx, out.ID); slices.ContainsFunc(meta.Tools, func(s ToolSpec) bool { return s.Name == "Scoped" }) {
		t.Fatalf("别的工作空间的会话照旧: %+v", meta.Tools)
	}
	if !slices.Equal(worker.Tools, mkRole("worker").Tools) {
		t.Fatalf("目录里的 Role 不变: %v", worker.Tools)
	}
}

// 装配方的快照类领域: 第一轮是上下文开头, 基线是排在输入之前的一条消息; 之后每一轮开跑时比较, 变了的增量附在这一轮第一条输入里
// (输入本身是最后一段), 没变不说; 领域不给的会话 (别的工作空间) 什么也没有.
func TestAssemblerSnapshotsBaselineThenDeltaPerRound(t *testing.T) {
	db := openDB(t)
	ctx := context.Background()
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var seen []string // 每次调模型时最后两条消息的各段文字
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		var texts []string
		for _, msg := range req.Messages[max(0, len(req.Messages)-2):] {
			for _, p := range msg.Parts {
				texts = append(texts, p.Text)
			}
		}
		mu.Lock()
		seen = append(seen, strings.Join(texts, "|"))
		mu.Unlock()
		return text("好"), nil
	}}
	var count atomic.Int32
	h, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: testCatalog{"worker": mkRole("worker")}, Model: m, Workspaces: testWorkspaces{},
		Config: Config{StopExitWait: 2 * time.Second}, Snapshots: []NamedSnapshot{{Name: "count", Snapshot: countSnapshot{&count}}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	e := &env{h: h, st: st}
	in, err := h.CreateSession(ctx, CreateParams{WorkspaceID: 9, Role: "worker", Input: "一"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, in.ID, 1)
	for i, text := range []string{"二", "三"} {
		if i == 0 {
			count.Store(4)
		}
		if err := h.Send(ctx, in.ID, SendParams{Text: text}); err != nil {
			t.Fatal(err)
		}
		e.waitRoundsDone(t, in.ID, i+2)
	}
	out, err := h.CreateSession(ctx, CreateParams{WorkspaceID: 8, Role: "worker", Input: "别处"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, out.ID, 1)
	mu.Lock()
	got := strings.Join(seen, "\n")
	mu.Unlock()
	want := "<system-reminder><![CDATA[COUNT:0]]></system-reminder>|一\n" +
		"好|<system-reminder><![CDATA[COUNT:0->4]]></system-reminder>|二\n" +
		"好|三\n" +
		"别处"
	if got != want {
		t.Fatalf("模型看到的:\n%s\n想要\n%s", got, want)
	}
	msgs, err := h.History(ctx, in.ID, -1, 100)
	if err != nil {
		t.Fatal(err)
	}
	var parts []loop.Part
	if err := json.Unmarshal(msgs[3].Parts, &parts); err != nil || len(parts) != 2 || parts[1].Text != "二" || parts[0].Origin == nil ||
		parts[0].Origin.Source != "count" || parts[0].Origin.Op != string(Delta) || string(parts[0].Origin.State) != "4" {
		t.Fatalf("增量附在输入里, 片段带来源, 操作与状态: %s", msgs[3].Parts)
	}
}
