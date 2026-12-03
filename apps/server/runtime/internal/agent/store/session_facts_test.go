package store

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 父会话问没问看这一轮的输入: 派生时的委派 (历史里第一条父会话的输入) 不算, 之后父会话来的输入 (第一轮进行中插进来的, 之后的轮) 都算.
func TestParentAskedReadsTheRoundsInputs(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "worker"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	for _, m := range []struct {
		seq, round int
		role, meta string
	}{
		{0, 1, "user", `{"input":"parent"}`}, // 委派
		{1, 1, "assistant", ``},
		{2, 2, "user", `{"input":"user"}`},
		{3, 2, "assistant", ``},
		{4, 3, "user", `{"input":"parent"}`},
		{5, 3, "assistant", ``},
		{6, 3, "user", `{"input":"parent"}`},
	} {
		var meta any
		if m.meta != "" {
			meta = m.meta
		}
		if _, err := st.q.ExecContext(ctx, `INSERT INTO agent_messages (session_id, seq, round, role, parts, meta) VALUES ($1,$2,$3,$4,'[]',$5)`,
			s.ID, m.seq, m.round, m.role, meta); err != nil {
			t.Fatal(err)
		}
	}
	for round, want := range map[int]bool{1: false, 2: false, 3: true} {
		if got, err := st.ParentAsked(ctx, s.ID, round); err != nil || got != want {
			t.Errorf("round %d: asked = %v (%v), want %v", round, got, err, want)
		}
	}
	if _, err := st.q.ExecContext(ctx, `INSERT INTO agent_messages (session_id, seq, round, role, parts, meta) VALUES ($1,7,1,'user','[]','{"input":"parent"}')`, s.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := st.ParentAsked(ctx, s.ID, 1); err != nil || !got {
		t.Errorf("a parent input after the delegation in round 1 is a question: %v %v", got, err)
	}
}

// Monitor 的输出: 知道的可送达位置记在行上; 按过门铃还没取时又有新行, 送达之后还剩没送达的就再按一次门铃.
// 送达时读到了东西或 shell 还没结束才再按 (结束之后什么也读不到就不再按, 不空转).
func TestMonitorRingsAgainForOutputPastTheDelivery(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "worker"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	sh := &session.Shell{SessionID: s.ID, WorkspaceID: 1, Command: "watch", Monitor: true}
	if err := st.InTx(ctx, func(tx *Tx) error { return tx.CreateShell(ctx, sh, 16) }); err != nil {
		t.Fatal(err)
	}
	observe := func(upto int64) bool {
		t.Helper()
		var rung bool
		if err := st.InTx(ctx, func(tx *Tx) (err error) { rung, err = tx.ObserveMonitor(ctx, sh.ID, s.ID, upto, 100); return err }); err != nil {
			t.Fatal(err)
		}
		return rung
	}
	pending := func() bool {
		t.Helper()
		cs, err := st.MonitorCursors(ctx, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(cs) == 1
	}
	if !observe(10) || !pending() {
		t.Fatal("new lines ring the session")
	}
	if observe(20) {
		t.Fatal("a pending ring is not rung twice")
	}
	// 取的时候只读到了 10 (新的行是之后写的): 送达之后还剩 10..20, 再按一次
	if ok, err := st.AdvanceMonitor(ctx, sh.ID, 0, 10, 1, true, 100); err != nil || !ok || !pending() {
		t.Fatalf("the rest rings again: %v %v pending=%v", ok, err, pending())
	}
	if ok, err := st.AdvanceMonitor(ctx, sh.ID, 10, 20, 1, true, 100); err != nil || !ok || pending() {
		t.Fatalf("everything delivered, no ring: %v %v pending=%v", ok, err, pending())
	}
	if !observe(30) {
		t.Fatal("more lines ring again")
	}
	if ok, err := st.AdvanceMonitor(ctx, sh.ID, 20, 20, 0, false, 100); err != nil || !ok || pending() {
		t.Fatalf("an ended shell whose read got nothing does not ring again: %v %v pending=%v", ok, err, pending())
	}
}

// 会话之间发消息的频率按信箱里入队的消息数: 窗口之内发给同一个会话的条数, 重复窗口之内内容相同的条数; 别的会话发的, 发给别的会话的不算.
func TestPeerSendsCountsQueuedMessagesInTheWindows(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	for i := 0; i < 4; i++ {
		if err := st.CreateSession(ctx, &session.Session{WorkspaceID: 1, Role: "worker"}); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for _, in := range []struct {
		from, to int64
		text     string
		ago      time.Duration
	}{
		{1, 2, "a", 10 * time.Second},
		{1, 2, "a", 2 * time.Minute},
		{1, 2, "b", 5 * time.Minute},
		{1, 2, "a", 20 * time.Minute}, // 出了窗口
		{3, 2, "a", time.Second},      // 别的会话发的
		{1, 4, "a", time.Second},      // 发给别的会话
	} {
		if _, err := st.q.ExecContext(ctx, `INSERT INTO agent_inputs (session_id, kind, text, from_session_id, created_at) VALUES ($1,$2,$3,$4,$5)`,
			in.to, session.InputPeer, in.text, in.from, now.Add(-in.ago)); err != nil {
			t.Fatal(err)
		}
	}
	if n, repeats, err := st.PeerSends(ctx, 1, 2, "a", now, 10*time.Minute, time.Minute); err != nil || n != 3 || repeats != 1 {
		t.Fatalf("n=%d repeats=%d err=%v, want 3 and 1", n, repeats, err)
	}
	if n, repeats, err := st.PeerSends(ctx, 1, 2, "c", now, 10*time.Minute, time.Minute); err != nil || n != 3 || repeats != 0 {
		t.Fatalf("other text: n=%d repeats=%d err=%v", n, repeats, err)
	}
}
