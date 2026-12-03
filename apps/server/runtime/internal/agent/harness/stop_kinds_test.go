package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// blockingFirstRound 是第一次调模型一直等到这一轮被取消, 之后的调用回复 reply 的模型; started 在第一次调用开始时收到一个值.
func blockingFirstRound(reply string) (*roleCtxModel, chan struct{}) {
	started := make(chan struct{}, 1)
	var calls atomic.Int32
	return &roleCtxModel{fn: func(ctx context.Context, _ string, _ loop.Request, _ int) (loop.Reply, error) {
		if calls.Add(1) == 1 {
			started <- struct{}{}
			<-ctx.Done()
			return loop.Reply{}, ctx.Err()
		}
		return text(reply), nil
	}}, started
}

// 同一个会话上同时到的 Interrupt 与 Stop 合成一次 stop, 类别取强的 (stop): 用户排着的输入照 stop 作废, 会话停下, 不开下一轮;
// 两个调用方拿到同一个结果, Stop hook 只触发一次.
func TestStopAndInterruptAtOnceMergeIntoOneStop(t *testing.T) {
	db := openDB(t)
	m, started := blockingFirstRound("should not run")
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	var stops atomic.Int32
	e.h.RegisterHook(hook.Hook{Name: "count", Event: hook.Stop, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		stops.Add(1)
		return hook.Output{}, nil
	}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "later", NextRound: true}); err != nil {
		t.Fatal(err)
	}
	atMark, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.seams.afterStopMark = func(id int64) {
		if id == s.ID {
			once.Do(func() { close(atMark); <-release })
		}
	}
	defer closeOnce(release)
	interrupted, stopped := make(chan error, 1), make(chan error, 1)
	go func() { interrupted <- e.h.Interrupt(ctx, s.ID, nil) }()
	waitCh(t, atMark) // interrupt 已把会话标为停止中, 还没轮到收尾
	go func() { stopped <- e.h.Stop(ctx, s.ID) }()
	waitFor(t, "stop 合进了正在做的那一次", func() bool {
		var kind string
		_ = db.QueryRow(`SELECT stop_kind FROM agent_sessions WHERE id=$1`, s.ID).Scan(&kind)
		return kind == string(session.StopKindStop)
	})
	e.h.mu.Lock()
	running := len(e.h.commands)
	e.h.mu.Unlock()
	if running != 1 {
		t.Fatalf("只做一次 stop: %d", running)
	}
	closeOnce(release)
	if err1, err2 := waitCh(t, interrupted), waitCh(t, stopped); err1 != nil || err2 != nil {
		t.Fatalf("两个调用方拿到同一个结果: %v %v", err1, err2)
	}
	time.Sleep(200 * time.Millisecond) // 不该再开一轮
	got := mustSession(t, e, s.ID)
	if got.Status != session.Stopped || got.Phase != session.PhaseNone || got.EndReason != "stop" || got.Round != 1 {
		t.Fatalf("按 stop 停下, 不开下一轮: %+v", got)
	}
	if queued, _ := e.st.QueuedInputs(ctx, s.ID); len(queued) != 0 {
		t.Fatalf("排着的输入按 stop 作废: %+v", queued)
	}
	if n := stops.Load(); n != 1 {
		t.Fatalf("Stop hook 只触发一次: %d", n)
	}
	if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("Stop 事件只有一条: %v", k)
	}
}

// Interrupt 留下用户排着的输入: 停完会话回到排队的轮, 接着开下一轮 (不会停在"已停止却有排队的输入");
// 那条输入被 UserPromptSubmit 阻止的话, 这一轮没开跑就结束, 会话停下, hook 不反复触发.
func TestInterruptKeepsTheUsersInputForTheNextRound(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		t.Run(map[bool]string{false: "开下一轮", true: "下一轮的输入被阻止"}[blocked], func(t *testing.T) {
			db := openDB(t)
			m, started := blockingFirstRound("next round done")
			e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
			var submits atomic.Int32
			if blocked {
				e.h.RegisterHook(hook.Hook{Name: "block-later", Event: hook.UserPromptSubmit, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
					if in.Prompt != "later" {
						return hook.Output{}, nil
					}
					submits.Add(1)
					return blockOut("not now"), nil
				}})
			}
			ctx := context.Background()
			s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
			waitCh(t, started)
			if err := e.h.Send(ctx, s.ID, SendParams{Text: "later", NextRound: true}); err != nil {
				t.Fatal(err)
			}
			if err := e.h.Interrupt(ctx, s.ID, nil); err != nil {
				t.Fatal(err)
			}
			got := e.waitRoundsDone(t, s.ID, 2)
			if !blocked {
				if got.EndReason != "natural" || e.reply(got) != "next round done" || got.Status != session.Stopped {
					t.Fatalf("留着的输入开了下一轮: %+v", got)
				}
				if !strings.Contains(e.historyText(t, s.ID), "later") {
					t.Fatalf("下一轮取走了留着的输入:\n%s", e.historyText(t, s.ID))
				}
				return
			}
			time.Sleep(300 * time.Millisecond) // 没有热循环: 不会一直重试那条输入
			got = mustSession(t, e, s.ID)
			if got.EndReason != "input_blocked" || got.Round != 2 || got.Status != session.Stopped || got.Phase != session.PhaseNone {
				t.Fatalf("被阻止的输入让下一轮没开跑就结束: %+v", got)
			}
			if n := submits.Load(); n != 1 {
				t.Fatalf("UserPromptSubmit 对那条输入只触发一次: %d", n)
			}
			if k := e.eventKinds(t, s.ID); count(k, "Stop:stop") != 1 || count(k, "Stop:input_blocked") != 1 {
				t.Fatalf("每一轮一条 Stop: %v", k)
			}
		})
	}
}

// 回复连着被输出上限截断而结束的一轮, StopFailure 的 error 是 max_output_tokens (Claude Code 的同名错误类型), 不是 unknown.
func TestStopFailureReportsMaxOutputTokensAfterRepeatedTruncation(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		return loop.Reply{Stop: loop.StopMaxTokens, Parts: []loop.Part{{Type: "text", Text: "long"}}}, nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	got := make(chan string, 1)
	e.h.RegisterHook(hook.Hook{Name: "failure", Event: hook.StopFailure, Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		select {
		case got <- in.Error:
		default:
		}
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if r := e.waitRoundsDone(t, s.ID, 1); r.EndReason != "api_error" {
		t.Fatalf("连着截断按 api_error 结束: %+v", r)
	}
	select {
	case kind := <-got:
		if kind != hook.ErrorMaxOutputTokens {
			t.Fatalf("StopFailure 的 error = %q, 想要 %q", kind, hook.ErrorMaxOutputTokens)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("StopFailure 没有触发")
	}
	for err, want := range map[error]string{
		fmt.Errorf("x: %w", loop.ErrMaxOutputTokens):                     hook.ErrorMaxOutputTokens,
		&loop.FailedRequest{Err: errors.New("429"), Cause: "rate_limit"}: hook.ErrorRateLimit,
		errors.New("something else"):                                     hook.ErrorUnknown,
	} {
		if got := errorType(err); got != want {
			t.Errorf("errorType(%v) = %q, 想要 %q", err, got, want)
		}
	}
}

// Interrupt 的 OnMark 在把会话标为停止中的同一个事务里调用: 它出错则标记一起回滚, 退避重试到成功, 成功的只有一次;
// 会话本来就停着 (没有标记) 时不调.
func TestInterruptCallsOnMarkInTheMarkTransaction(t *testing.T) {
	db := openDB(t)
	m, started := blockingFirstRound("done")
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	waitCh(t, started)
	var calls, marked atomic.Int32
	onMark := func(ctx context.Context, tx *store.Store) error {
		cur, err := tx.Session(ctx, s.ID)
		if err != nil {
			return err
		}
		if !cur.Stopping() {
			t.Errorf("OnMark runs after the mark in its transaction: %+v", cur)
		}
		if calls.Add(1) == 1 {
			return errors.New("boom")
		}
		marked.Add(1)
		return nil
	}
	if err := e.h.Interrupt(ctx, s.ID, onMark); err != nil {
		t.Fatal(err)
	}
	if got := mustSession(t, e, s.ID); got.Status != session.Stopped {
		t.Fatalf("stopped: %+v", got)
	}
	if err := e.h.Interrupt(ctx, s.ID, onMark); err != nil {
		t.Fatal(err)
	}
	if c, n := calls.Load(), marked.Load(); c != 2 || n != 1 {
		t.Fatalf("a failed OnMark rolls the mark back and is retried; a stopped session is not marked: %d calls, %d committed", c, n)
	}
}
