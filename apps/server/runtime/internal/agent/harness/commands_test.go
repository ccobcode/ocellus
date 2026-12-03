package harness

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 参数代入 Skill 全文, 同 Claude Code: $ARGUMENTS 是全部, $ARGUMENTS[N] 与 $N 是第 N 个 (引号括起的算一个); 没有占位时接在最后.
func TestSubstituteArguments(t *testing.T) {
	cases := []struct{ body, args, want string }{
		{"看看 $ARGUMENTS 吧", "a.md b.md", "看看 a.md b.md 吧"},
		{"文档 $ARGUMENTS[0], 章节 $1, 没有 $2.", `api.md "2 3"`, "文档 api.md, 章节 2 3, 没有 ."},
		{"没有占位", "x y", "没有占位\n\nARGUMENTS: x y"},
		{"没有占位", "", "没有占位"},
	}
	for _, c := range cases {
		if got := substituteArguments(c.body, c.args); got != c.want {
			t.Errorf("substituteArguments(%q, %q) = %q, 应为 %q", c.body, c.args, got, c.want)
		}
	}
	if got := commandTags("p:review", "api.md 3"); got != "<command-name>/p:review</command-name>\n<command-message>p:review</command-message>\n<command-args><![CDATA[api.md 3]]></command-args>" {
		t.Fatalf("命令标签同 Claude Code: %q", got)
	}
}

// /compact: 闲着时把上次以来的对话总结成摘要, 要求写进摘要请求, 事件的 trigger 是 manual, 不开一轮; 有进行中的轮时拒绝; 没有可压缩的给出提示.
func TestManualCompaction(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var prompts []string
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" && strings.Contains(last.Parts[0].Text, "compact the conversation above") {
			mu.Lock()
			prompts = append(prompts, last.Parts[0].Text)
			mu.Unlock()
			return text("<summary>摘要内容</summary>"), nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	e.waitRoundsDone(t, s.ID, 1)
	e.waitState(t, s.ID, session.Stopped)
	if err := e.h.Compact(ctx, s.ID, "保留待办清单"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "压缩完成", func() bool {
		msgs, _ := e.h.History(ctx, s.ID, -1, 100)
		for _, m := range msgs {
			var parts []loop.Part
			_ = json.Unmarshal(m.Parts, &parts)
			if len(parts) > 0 && parts[0].Type == "compaction" && parts[0].Summary == "摘要内容" {
				return true
			}
		}
		return false
	})
	e.waitState(t, s.ID, session.Stopped)
	got := mustSession(t, e, s.ID)
	if got.Round != 1 {
		t.Fatalf("/compact 不开一轮: %+v", got)
	}
	mu.Lock()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "保留待办清单") {
		t.Fatalf("要求写进摘要请求: %q", prompts)
	}
	mu.Unlock()
	evs, _ := e.st.Events(ctx, 1000)
	manual := 0
	for _, ev := range evs {
		var p struct {
			Trigger string `json:"trigger"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		if ev.SessionID == s.ID && (ev.Kind == "PreCompact" || ev.Kind == "PostCompact") && p.Trigger == "manual" {
			manual++
		}
	}
	if manual != 2 {
		t.Fatalf("PreCompact / PostCompact 的 trigger 是 manual: %d", manual)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:natural") != 1 {
		t.Fatalf("/compact 不触发 Stop: %v", k)
	}

	// 刚压缩过, 没有新的对话: 不调模型, 给出提示, 会话照常.
	if err := e.h.Compact(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	e.waitState(t, s.ID, session.Stopped)
	mu.Lock()
	if len(prompts) != 1 {
		t.Fatalf("没有可压缩的不调模型: %d", len(prompts))
	}
	mu.Unlock()

	// 有进行中的轮 (排队也算) 时拒绝.
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "more"}); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Compact(ctx, s.ID, ""); !errors.Is(err, ErrBusy) {
		t.Fatalf("运行中拒绝: %v", err)
	}
}

// stop 停在压缩里: 压缩不是轮 —— 不计轮, 不动上一轮的结束原因 (上一轮失败的仍是失败), 不触发 Stop hook, 也不写 Stop 事件; 那条 /compact 作废, 会话停下.
func TestStopDuringACompactionCountsNoRound(t *testing.T) {
	db := openDB(t)
	compacting := make(chan struct{}, 1)
	var calls atomic.Int32
	m := &roleCtxModel{fn: func(ctx context.Context, _ string, req loop.Request, _ int) (loop.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == "user" && strings.Contains(last.Parts[len(last.Parts)-1].Text, "compact the conversation above") {
			compacting <- struct{}{}
			<-ctx.Done()
			return loop.Reply{}, ctx.Err()
		}
		if calls.Add(1) == 1 {
			return text("done"), nil
		}
		return loop.Reply{}, errors.New("upstream exploded")
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	var stops atomic.Int32
	for _, ev := range []hook.Event{hook.Stop, hook.StopFailure} {
		e.h.RegisterHook(hook.Hook{Name: "count-" + string(ev), Event: ev, Handle: func(context.Context, hook.Input) (hook.Output, error) {
			stops.Add(1)
			return hook.Output{}, nil
		}})
	}
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "hi"})
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	failed := e.waitRoundsDone(t, s.ID, 2)
	e.waitState(t, s.ID, session.Stopped)
	if failed.EndReason != "api_error" || stops.Load() != 2 {
		t.Fatalf("前提: 第二轮失败了: %+v (%d)", failed, stops.Load())
	}
	if err := e.h.Compact(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	waitCh(t, compacting)
	if cur := mustSession(t, e, s.ID); cur.Phase != session.PhaseCompacting || cur.Status != session.Running {
		t.Fatalf("压缩期间是压缩阶段, 运行中: %+v", cur)
	}
	if err := e.h.Stop(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	got := mustSession(t, e, s.ID)
	if got.Round != 2 || got.EndReason != "api_error" || got.ErroredAt == nil || got.Status != session.Stopped || got.Phase != session.PhaseNone {
		t.Fatalf("停在压缩里不计轮, 上一轮的结束原因不动: %+v", got)
	}
	if n := stops.Load(); n != 2 {
		t.Fatalf("不触发 Stop hook: %d", n)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 0 {
		t.Fatalf("不写 Stop 事件: %v", k)
	}
	if queued, _ := e.st.QueuedInputs(ctx, s.ID); len(queued) != 0 {
		t.Fatalf("那条 /compact 作废: %+v", queued)
	}
}
