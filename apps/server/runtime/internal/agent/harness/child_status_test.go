package harness

import (
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 子会话这一轮结束的状态词只有 completed, failed, stopped, 原因写在 summary 里 (说法同 Claude Code): 结果不完整写成 partial result,
// 还没停的子会话 (自己的后台工作还在跑) 写成在等它们, 读通知的人不会把它们当成正常做完了.
func TestChildNotificationsSayHowTheRoundEnded(t *testing.T) {
	for _, tc := range []struct {
		reason        string
		status        string
		summary, idle string
	}{
		{"natural", "completed", `Agent "x" finished`, `Agent "x" is waiting on its own background work`},
		{"max_turns", "completed", `Agent "x" stopped at its turn limit (partial result)`, ""},
		{"api_error", "failed", `Agent "x" failed: boom`, ""},
		{"timeout", "stopped", `Agent "x" was stopped at its time limit (partial result)`, ""},
		{"stop", "stopped", `Agent "x" was stopped`, ""},
		{"retired", "stopped", `Agent "x" was stopped`, ""},
		{"restart", "stopped", `Agent "x" was stopped by an Ocellus restart`, ""},
		{"hook_stop", "stopped", `Agent "x" was stopped by a hook`, ""},
		{"input_blocked", "stopped", `Agent "x" was stopped: a hook blocked its input`, ""},
	} {
		s := &session.Session{Title: "x", Status: session.Stopped, EndReason: tc.reason, Error: "boom", ErroredAt: new(time.Now())}
		if status, summary := childOutcome(s); status != tc.status || summary != tc.summary {
			t.Errorf("end reason %s: %q %q, want %q %q", tc.reason, status, summary, tc.status, tc.summary)
		}
		if tc.idle == "" {
			continue
		}
		s.Status = session.Idle
		if status, summary := childOutcome(s); status != tc.status || summary != tc.idle {
			t.Errorf("end reason %s, still running: %q %q, want %q %q", tc.reason, status, summary, tc.status, tc.idle)
		}
	}
}
