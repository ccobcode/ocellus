package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 每种阶段迁移之后, 会话与它的父会话的状态都等于按定义重算的结果 (阶段不是 none 为运行中, 否则有存活的依赖为空闲, 否则已停止);
// 离开一轮 (或压缩) 时有事要做 (没取的输入, 门铃响着) 就排队开下一轮. 覆盖输入, 门铃, 子会话, 后台 shell 的全部组合.
func TestEveryPhaseTransitionLeavesTheStatusTheDefinitionGives(t *testing.T) {
	st := testStore(t)
	db := st.db
	ctx := context.Background()
	type combo struct{ input, bell, child, shell bool }
	var combos []combo
	for i := range 16 {
		combos = append(combos, combo{i&1 != 0, i&2 != 0, i&4 != 0, i&8 != 0})
	}
	batch := json.RawMessage(`[{"call":{"id":"t"}}]`)
	transitions := []struct {
		name  string
		from  session.Phase
		to    session.Phase // 空: 离开一轮, 按有没有事要做排队或回到 none
		round int
		stop  bool
		do    func(tx *Tx, id int64) error
	}{
		{"开跑", session.PhaseQueued, session.PhaseRunning, 0, false, func(tx *Tx, id int64) error {
			_, err := tx.BeginRound(ctx, id, time.Now().Add(time.Hour))
			return err
		}},
		{"挂起", session.PhaseRunning, session.PhaseSuspended, 1, false, func(tx *Tx, id int64) error { return tx.SetBatch(ctx, id, batch) }},
		{"续跑", session.PhaseSuspended, session.PhaseRunning, 1, false, func(tx *Tx, id int64) error { return tx.ClearBatch(ctx, id) }},
		{"结束在执行的轮", session.PhaseRunning, "", 1, false, func(tx *Tx, id int64) error {
			_, _, err := tx.EndRound(ctx, id, RoundEnd{Round: 1, Reason: "natural"})
			return err
		}},
		{"结束挂起的轮", session.PhaseSuspended, "", 1, false, func(tx *Tx, id int64) error {
			_, _, err := tx.EndRound(ctx, id, RoundEnd{Round: 1, Reason: "timeout"})
			return err
		}},
		{"没开跑就结束", session.PhaseQueued, "", 0, false, func(tx *Tx, id int64) error {
			_, _, err := tx.EndRound(ctx, id, RoundEnd{Round: 1, Reason: "input_blocked"})
			return err
		}},
		{"收回排队的轮", session.PhaseQueued, "", 0, false, func(tx *Tx, id int64) error { return tx.Unqueue(ctx, id) }},
		{"开始压缩", session.PhaseQueued, session.PhaseCompacting, 0, false, func(tx *Tx, id int64) error { return tx.BeginCompaction(ctx, id) }},
		{"压缩完", session.PhaseCompacting, "", 0, false, func(tx *Tx, id int64) error { return tx.EndCompaction(ctx, id) }},
		{"stop 在执行的轮", session.PhaseRunning, "", 1, true, func(tx *Tx, id int64) error {
			_, _, err := tx.FinishStop(ctx, id)
			return err
		}},
		{"stop 排队的轮", session.PhaseQueued, "", 0, true, func(tx *Tx, id int64) error {
			_, _, err := tx.FinishStop(ctx, id)
			return err
		}},
		{"stop 压缩", session.PhaseCompacting, "", 0, true, func(tx *Tx, id int64) error {
			_, _, err := tx.FinishStop(ctx, id)
			return err
		}},
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	statusOf := func(id int64) (session.Status, session.Phase) {
		t.Helper()
		s, err := st.Session(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return s.Status, s.Phase
	}
	for _, tr := range transitions {
		for _, c := range combos {
			t.Run(fmt.Sprintf("%s/%+v", tr.name, c), func(t *testing.T) {
				parent := &session.Session{WorkspaceID: 1, Role: "r"}
				if err := st.CreateSession(ctx, parent); err != nil {
					t.Fatal(err)
				}
				s := &session.Session{WorkspaceID: 1, Role: "r", ParentSessionID: &parent.ID, Depth: 1}
				if err := st.CreateSession(ctx, s); err != nil {
					t.Fatal(err)
				}
				exec(`UPDATE agent_sessions SET phase=$2, round=$3 WHERE id=$1`, s.ID, tr.from, tr.round)
				if tr.round > 0 {
					exec(`INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, $2, 'run')`, s.ID, tr.round)
				}
				if tr.from == session.PhaseSuspended {
					exec(`UPDATE agent_sessions SET batch=$2 WHERE id=$1`, s.ID, []byte(batch))
				}
				if tr.stop {
					exec(`UPDATE agent_sessions SET stop_kind='stop', stop_reason='stop' WHERE id=$1`, s.ID)
				}
				if c.input {
					exec(`INSERT INTO agent_inputs (session_id, kind, text) VALUES ($1, 'user', 'x')`, s.ID)
				}
				if c.bell {
					exec(`UPDATE agent_sessions SET event_seq = event_seq + 1 WHERE id=$1`, s.ID)
				}
				if c.child {
					kid := &session.Session{WorkspaceID: 1, Role: "r", ParentSessionID: &s.ID, Depth: 2}
					if err := st.CreateSession(ctx, kid); err != nil {
						t.Fatal(err)
					}
					exec(`UPDATE agent_sessions SET phase='running', status='running', round=1 WHERE id=$1`, kid.ID)
				}
				if c.shell {
					exec(`INSERT INTO agent_shells (session_id, workspace_id, command) VALUES ($1, 1, 'sleep')`, s.ID)
				}
				if err := st.InTx(ctx, func(tx *Tx) error { return tx.syncStatus(ctx, s.ID) }); err != nil {
					t.Fatal(err)
				}

				err := st.InTx(ctx, func(tx *Tx) error { return tr.do(tx, s.ID) })
				if tr.stop && (c.child || c.shell) {
					if !errors.Is(err, ErrSubtreeActive) {
						t.Fatalf("还有存活的依赖, stop 不能先收尾: %v", err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				want := tr.to
				if want == "" {
					want = session.PhaseNone
					if c.input || c.bell {
						want = session.PhaseQueued
					}
				}
				status, phase := statusOf(s.ID)
				if phase != want {
					t.Fatalf("阶段 %s, 想要 %s", phase, want)
				}
				live := c.child || c.shell
				wantStatus := session.Stopped
				switch {
				case phase != session.PhaseNone:
					wantStatus = session.Running
				case live:
					wantStatus = session.Idle
				}
				if status != wantStatus {
					t.Fatalf("状态 %s, 按定义是 %s", status, wantStatus)
				}
				parentStatus, _ := statusOf(parent.ID)
				wantParent := session.Idle
				if status == session.Stopped {
					wantParent = session.Stopped
				}
				if parentStatus != wantParent {
					t.Fatalf("父会话 %s, 按定义是 %s", parentStatus, wantParent)
				}
			})
		}
	}
}

// 一轮里写下的每条消息都记这一轮的轮号: 开跑事务里写的 (还在排队时就算正要开的那一轮), 轮中插进来的输入, 子会话的结果,
// 后台 shell 的结束, 挂起之后续跑写的; 不在轮里写的 (压缩) 记 0; 下一轮从下一个号起.
func TestMessagesWrittenDuringARoundShareItsNumber(t *testing.T) {
	st := testStore(t)
	ctx := context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "r"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 1, Role: "r", ParentSessionID: &s.ID, Depth: 1}
	if err := st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	seq := 0
	write := func(tx *Tx, what string) *session.Message {
		t.Helper()
		m := &session.Message{SessionID: s.ID, Seq: seq, Role: "user", Parts: json.RawMessage(fmt.Sprintf(`[{"type":"text","text":%q}]`, what))}
		seq++
		if err := tx.AppendMessage(ctx, m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	in := func(fn func(tx *Tx) error) {
		t.Helper()
		if err := st.InTx(ctx, fn); err != nil {
			t.Fatal(err)
		}
	}
	var got []string
	note := func(m *session.Message, what string) { got = append(got, fmt.Sprintf("%s:%d", what, m.Round)) }

	if err := st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "go"}); err != nil {
		t.Fatal(err)
	}
	in(func(tx *Tx) error { // 开跑事务: 先写还没送达的事与输入, 再开这一轮
		note(write(tx, "event"), "开跑前写的事")
		note(write(tx, "input"), "开跑前写的输入")
		_, err := tx.BeginRound(ctx, s.ID, time.Now().Add(time.Hour))
		return err
	})
	if err := st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "cut in"}); err != nil {
		t.Fatal(err)
	}
	in(func(tx *Tx) error { note(write(tx, "cut in"), "插进来的输入"); return nil })
	in(func(tx *Tx) error {
		seq, err := tx.RingSession(ctx, s.ID)
		if err != nil {
			return err
		}
		if err := tx.OweChildNotification(ctx, child.ID, "<child>", seq); err != nil {
			return err
		}
		note(write(tx, "child"), "子会话的结果")
		return tx.SetBatch(ctx, s.ID, json.RawMessage(`[]`))
	})
	in(func(tx *Tx) error {
		note(write(tx, "results"), "续跑的工具结果")
		return tx.ClearBatch(ctx, s.ID)
	})
	sh := &session.Shell{SessionID: s.ID, WorkspaceID: 1, Command: "sleep"}
	in(func(tx *Tx) error { return tx.CreateShell(ctx, sh, 10) })
	in(func(tx *Tx) error {
		if _, err := tx.EndShell(ctx, sh.ID, "natural", nil); err != nil {
			return err
		}
		note(write(tx, "shell"), "shell 的结束")
		_, _, err := tx.EndRound(ctx, s.ID, RoundEnd{Round: 1, Reason: "natural"})
		return err
	})
	in(func(tx *Tx) error { // 门铃与输入还在: 排着下一轮; 先压缩 (不是一轮)
		if err := tx.Unqueue(ctx, s.ID); err != nil {
			return err
		}
		return nil
	})
	in(func(tx *Tx) error {
		if _, err := tx.q.ExecContext(ctx, `UPDATE agent_inputs SET processed_at=now() WHERE session_id=$1`, s.ID); err != nil {
			return err
		}
		if err := tx.AckEvents(ctx, s.ID, 1<<30); err != nil {
			return err
		}
		if err := tx.Unqueue(ctx, s.ID); err != nil {
			return err
		}
		if err := tx.BeginCompaction(ctx, s.ID); err != nil {
			return err
		}
		note(write(tx, "summary"), "压缩")
		return tx.EndCompaction(ctx, s.ID)
	})
	if err := st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "next"}); err != nil {
		t.Fatal(err)
	}
	in(func(tx *Tx) error {
		if _, err := tx.BeginRound(ctx, s.ID, time.Now().Add(time.Hour)); err != nil {
			return err
		}
		note(write(tx, "next"), "下一轮")
		return nil
	})
	want := []string{"开跑前写的事:1", "开跑前写的输入:1", "插进来的输入:1", "子会话的结果:1", "续跑的工具结果:1", "shell 的结束:1", "压缩:0", "下一轮:2"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("消息的轮号:\n%v\n想要\n%v", got, want)
	}
	msgs, err := st.Messages(ctx, s.ID, -1, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i, m := range msgs {
		if fmt.Sprintf("%d", m.Round) != want[i][len(want[i])-1:] {
			t.Fatalf("读回来的轮号与写下的一致: %d %+v", i, m)
		}
	}
}
