package api

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// streamHarness 的工作空间流给出事先排好的几帧, 然后结束.
type streamHarness struct {
	harnessAPI
	frames []harness.Feedback
}

func (s streamHarness) SubscribeWorkspace(context.Context, int64) (<-chan harness.Feedback, error) {
	ch := make(chan harness.Feedback, len(s.frames))
	for _, fb := range s.frames {
		ch <- fb
	}
	close(ch)
	return ch, nil
}

// ownedAutomators 让会话 7 属于一个 Automator.
type ownedAutomators struct{ noAutomators }

func (ownedAutomators) Owners(_ context.Context, roots []int64) (map[int64]automator.Owner, error) {
	return map[int64]automator.Owner{7: {AutomatorID: "motive:automator", TeamID: 2, TeamName: "Motive"}}, nil
}

func (ownedAutomators) OwnerOf(_ context.Context, id int64) (*automator.Owner, error) {
	if id != 7 {
		return nil, nil
	}
	return &automator.Owner{AutomatorID: "motive:automator", TeamID: 2, TeamName: "Motive"}, nil
}

// 工作空间流把会话行写成 SSE 的 session 事件, 带上团队归属 (同会话接口); 彻底删除的会话只有 id, 没有会话行.
func TestTheWorkspaceStreamWritesSessionFramesWithTheirOwner(t *testing.T) {
	h := newHandler(t, Deps{
		Harness: streamHarness{frames: []harness.Feedback{
			{Kind: "session", SessionID: 7, Session: &session.Session{ID: 7, RootSessionID: 7, WorkspaceID: 3, Status: session.Running, Phase: session.PhaseRunning}},
			{Kind: "session", SessionID: 8},
		}},
		Engine: ownedAutomators{},
	})
	w := do(h, "GET", "/workspaces/3/stream", "")
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("SSE: %d %q", w.Code, w.Header().Get("Content-Type"))
	}
	events := strings.Split(strings.TrimSpace(w.Body.String()), "\n\n")
	if len(events) != 2 {
		t.Fatalf("两帧: %q", w.Body.String())
	}
	for _, want := range []string{"event: session\n", `"session_id":7`, `"phase":"running"`, `"automator_id":"motive:automator"`, `"team_id":2`, `"team_name":"Motive"`} {
		if !strings.Contains(events[0], want) {
			t.Errorf("会话行带归属, 缺 %s: %s", want, events[0])
		}
	}
	if !strings.Contains(events[1], `"session_id":8`) || strings.Contains(events[1], `"session":`) {
		t.Errorf("彻底删除的会话只有 id: %s", events[1])
	}
}
