package automator_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// usageModel 同 fakeModel, 回复带用量.
type usageModel struct{ fakeModel }

func (usageModel) Stream(_ context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	return loop.Reply{Stop: "end", Parts: []loop.Part{{Type: "text", Text: "ok"}}, Usage: loop.Usage{Input: 1200, CacheRead: 800, Output: 30}}, nil
}

// Scope 只读: 开关名下的会话 (快照: 标签, 角色, 状态, 轮次, 结束原因; 删了的是 deleted), 按 id 读会话的历史 ——
// 与直接问 Harness 读到的一致; 只读得到开关所在工作空间的会话.
func TestScopeReadsTheSwitchsSessionsAndTheirHistory(t *testing.T) {
	st, ctx := setup(t), context.Background()
	type read struct {
		sessions []automator.SessionInfo
		history  []session.Message
		errs     []error
		foreign  error
	}
	var mu sync.Mutex
	var got *read
	var foreignID int64
	p := probe{name: "reader", rules: []automator.Rule{
		{Name: "on", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "gone", Role: "reader:worker"})},
		{Name: "read", On: automator.OnHook(string(hook.Stop)), When: func(ev automator.Event) bool { return ev.Info().AgentType == "reader:worker" },
			Do: func(ctx context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
				id := ev.Info().SessionID
				r := &read{}
				var err1, err2 error
				r.sessions, err1 = s.Sessions(ctx)
				r.history, err2 = s.History(ctx, id, -1, 50)
				_, r.foreign = s.Session(ctx, foreignID)
				r.errs = []error{err1, err2}
				mu.Lock()
				got = r
				mu.Unlock()
				return nil, nil
			}},
	}}
	h, eng := startModel(t, st, usageModel{}, p, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	other, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 8, Role: "reader:worker"})
	if err != nil {
		t.Fatal(err)
	}
	foreignID = other.ID
	sw := turnOn(t, eng, 7, "reader:flow")
	var gone int64
	waitFor(t, "开关打开建了会话", func() bool { gone = labelSession(t, st, sw.ID, "gone"); return gone > 0 })
	if err := h.Delete(ctx, gone); err != nil {
		t.Fatal(err)
	}
	w := ownedSession(t, h, sw.ID, 7, "w", "reader:worker", "")
	if err := h.Send(ctx, w, harness.SendParams{Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "规则读到了会话", func() bool { mu.Lock(); defer mu.Unlock(); return got != nil })

	mu.Lock()
	defer mu.Unlock()
	for _, err := range got.errs {
		if err != nil {
			t.Fatalf("读会话出错: %v", err)
		}
	}
	if len(got.sessions) != 2 || got.sessions[0] != (automator.SessionInfo{Label: "gone", SessionID: gone, Status: automator.SessionDeleted}) ||
		got.sessions[1].Label != "w" || got.sessions[1].SessionID != w || got.sessions[1].Role != "reader:worker" || got.sessions[1].Round != 1 || got.sessions[1].Phase != session.PhaseNone ||
		got.sessions[1].EndReason != "natural" || got.sessions[1].Status != string(session.Stopped) {
		t.Fatalf("开关名下的会话快照, 按创建顺序: %+v", got.sessions)
	}
	wantHistory, err := h.History(ctx, w, -1, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(wantHistory) < 2 || len(got.history) != len(wantHistory) {
		t.Fatalf("历史应与 Harness API 读到的一致: scope %d 条, harness %d 条", len(got.history), len(wantHistory))
	}
	if !errors.Is(got.foreign, automator.ErrSessionNotFound) {
		t.Fatalf("别的工作空间的会话读不到: %v", got.foreign)
	}
}

// Scope exposes SessionUsage, StopSession (scoped to plugin-owned sessions in the workspace), and NotifySession (scoped to workspace).
func TestScopeSessionUsageStopAndNotify(t *testing.T) {
	st, ctx := setup(t), context.Background()
	h, eng := startModel(t, st, usageModel{}, probe{name: "rd"}, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw := ensureTeam(t, eng, 7, "rd:flow")
	w := ownedSession(t, h, sw.ID, 7, "w", "rd:worker", "hello")
	waitFor(t, "owned session completed", func() bool { s, _ := h.Session(ctx, w); return roundsDone(s) == 1 })
	userSess, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 7, Role: "rd:worker"})
	if err != nil {
		t.Fatal(err)
	}
	otherWS, err := h.CreateSession(ctx, harness.CreateParams{WorkspaceID: 8, Role: "rd:worker"})
	if err != nil {
		t.Fatal(err)
	}

	s := eng.ScopeOf(7, sw.ID, "rd:flow")
	u, err := s.SessionUsage(ctx, []automator.UsageWindow{{SessionID: w}})
	if err != nil || u.InputTokens != 1200 || u.CachedInputTokens != 800 || u.OutputTokens != 30 {
		t.Fatalf("SessionUsage: %+v %v", u, err)
	}
	if _, err := s.SessionUsage(ctx, []automator.UsageWindow{{SessionID: otherWS.ID}}); !errors.Is(err, automator.ErrSessionNotFound) {
		t.Fatalf("foreign workspace SessionUsage should fail: %v", err)
	}

	// StopSession allows stopping sessions owned by the caller's plugin, refuses user sessions and foreign plugins.
	if err := s.StopSession(ctx, "rd", w, 0, ""); err != nil {
		t.Fatalf("StopSession on own team session: %v", err)
	}
	if err := s.StopSession(ctx, "other", w, 0, ""); !errors.Is(err, automator.ErrInvalid) {
		t.Fatalf("StopSession by foreign plugin should fail with ErrInvalid: %v", err)
	}
	if err := s.StopSession(ctx, "rd", userSess.ID, 0, ""); !errors.Is(err, automator.ErrInvalid) {
		t.Fatalf("StopSession on user session should fail with ErrInvalid: %v", err)
	}

	// NotifySession sends external input to a session in the same workspace, refuses foreign workspace.
	if err := s.NotifySession(ctx, userSess.ID, "rd", "done"); err != nil {
		t.Fatalf("NotifySession in workspace: %v", err)
	}
	waitFor(t, "user session received notification", func() bool { ss, _ := h.Session(ctx, userSess.ID); return roundsDone(ss) == 1 })
	if err := s.NotifySession(ctx, otherWS.ID, "rd", "nope"); !errors.Is(err, automator.ErrSessionNotFound) {
		t.Fatalf("NotifySession across workspaces should fail: %v", err)
	}
}
