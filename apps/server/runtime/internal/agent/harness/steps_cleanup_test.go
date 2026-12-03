package harness

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

func TestCompletedStepsClearOnlyWhenAStartedRoundEnds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		phase  session.Phase
		reason loop.EndReason
		stop   bool
		clear  bool
	}{
		{"natural", session.PhaseRunning, loop.EndNatural, false, true},
		{"max_turns", session.PhaseRunning, loop.EndMaxTurns, false, true},
		{"api_error", session.PhaseRunning, loop.EndAPIError, false, true},
		{"timeout", session.PhaseSuspended, loop.EndTimeout, false, true},
		{"restart", session.PhaseRunning, EndRestart, false, true},
		{"stop_running", session.PhaseRunning, loop.EndStop, true, true},
		{"stop_suspended", session.PhaseSuspended, loop.EndStop, true, true},
		{"stop_idle", session.PhaseNone, loop.EndStop, true, false},
		{"stop_queued", session.PhaseQueued, loop.EndStop, true, false},
		{"stop_compacting", session.PhaseCompacting, loop.EndStop, true, false},
		{"input_blocked", session.PhaseQueued, endInputBlocked, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := openDB(t)
			e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("planner"))
			ctx := context.Background()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner"})
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if err := e.st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "done", Status: session.StepCompleted}); err != nil {
					t.Fatal(err)
				}
			}
			if tc.phase == session.PhaseRunning || tc.phase == session.PhaseSuspended {
				putInRound(t, db, s.ID, 1, 0, tc.phase, "")
			} else if _, err := db.Exec(`UPDATE agent_sessions SET phase=$2 WHERE id=$1`, s.ID, tc.phase); err != nil {
				t.Fatal(err)
			}
			if tc.stop {
				if _, err := db.Exec(`UPDATE agent_sessions SET stop_kind='stop', stop_reason='stop' WHERE id=$1`, s.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.st.InTx(ctx, func(tx *store.Tx) error {
				if tc.stop {
					_, err := e.h.finishStop(tx, s.ID, session.StopKindStop, nil)
					return err
				}
				_, err := e.h.endRound(tx, s.ID, End{Round: 1, Reason: tc.reason})
				return err
			}); err != nil {
				t.Fatal(err)
			}
			steps, err := e.st.Steps(ctx, s.ID)
			want := 2
			if tc.clear {
				want = 0
			}
			if err != nil || len(steps) != want {
				t.Fatalf("steps after %s: %+v %v", tc.name, steps, err)
			}
		})
	}
}

func TestRoundEndRetainsTheWholeMixedStepList(t *testing.T) {
	for _, status := range []string{session.StepPending, session.StepInProgress} {
		t.Run(status, func(t *testing.T) {
			e, _ := newEnvFull(t, openDB(t), okModel("done"), Config{}, nil, mkRole("planner"))
			ctx := context.Background()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner"})
			if err != nil {
				t.Fatal(err)
			}
			for _, state := range []string{session.StepCompleted, status} {
				if err := e.st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "step", Status: state}); err != nil {
					t.Fatal(err)
				}
			}
			before, err := e.st.Steps(ctx, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.h.Send(ctx, s.ID, SendParams{Text: "finish"}); err != nil {
				t.Fatal(err)
			}
			e.waitRoundsDone(t, s.ID, 1)
			after, err := e.st.Steps(ctx, s.ID)
			if err != nil || !reflect.DeepEqual(before, after) {
				t.Fatalf("mixed list changed: before=%+v after=%+v err=%v", before, after, err)
			}
		})
	}
}

func TestCompletedStepsRemainDuringSuspensionAndClearAfterResume(t *testing.T) {
	m := &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		switch step {
		case 0:
			return call("create", "StepCreate", `{"subject":"done"}`), nil
		case 1:
			return call("complete", "StepUpdate", `{"stepId":"1","status":"completed"}`), nil
		case 2:
			return call("ask", "AskUserQuestion", questionInput), nil
		}
		return text("finished"), nil
	}}
	e, _ := newEnvFull(t, openDB(t), m, Config{}, nil, mkRole("planner", "StepCreate", "StepUpdate", "AskUserQuestion"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner", Input: "plan"})
	if err != nil {
		t.Fatal(err)
	}
	var q *question.Request
	waitFor(t, "completed plan is suspended", func() bool {
		questions, _ := e.st.SessionQuestions(ctx, s.ID, question.StatusOpen)
		ss, _ := e.st.Session(ctx, s.ID)
		if ss == nil || !ss.Suspended() || len(questions) != 1 {
			return false
		}
		q = questions[0]
		return true
	})
	steps, err := e.st.Steps(ctx, s.ID)
	if err != nil || len(steps) != 1 || steps[0].Status != session.StepCompleted {
		t.Fatalf("list cleared before the round ended: %+v %v", steps, err)
	}
	if _, err := e.h.AnswerUserQuestion(ctx, q.ID, question.Answers{"Which database?": "PostgreSQL"}, "user"); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if steps, err := e.st.Steps(ctx, s.ID); err != nil || len(steps) != 0 {
		t.Fatalf("list not cleared after resume: %+v %v", steps, err)
	}
}

func TestCompletedStepCleanupPublishesAfterCommitIncludingALostReply(t *testing.T) {
	for _, lost := range []bool{false, true} {
		name := "commit"
		if lost {
			name = "lost_reply"
		}
		t.Run(name, func(t *testing.T) {
			db, faults := openFaultDB(t)
			e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("planner"))
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner"})
			if err != nil {
				t.Fatal(err)
			}
			if err := e.st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "done", Status: session.StepCompleted}); err != nil {
				t.Fatal(err)
			}
			feed, err := e.h.Subscribe(ctx, s.ID, 1<<30)
			if err != nil {
				t.Fatal(err)
			}
			deletions := faults.watch("DELETE FROM agent_steps")
			var lostReply *faultRule
			if lost {
				lostReply = faults.loseCommitReplyWhen("DELETE FROM agent_steps", 1)
			}
			if err := e.h.Send(ctx, s.ID, SendParams{Text: "finish"}); err != nil {
				t.Fatal(err)
			}
			sawPlan := false
			deadline := time.After(15 * time.Second)
			for {
				select {
				case fb, ok := <-feed:
					if !ok {
						t.Fatal("feedback stream closed before cleanup")
					}
					if fb.Kind != "steps" {
						continue
					}
					if len(fb.Steps) > 0 {
						sawPlan = true
						continue
					}
					ss, err := e.st.Session(ctx, s.ID)
					if !sawPlan || err != nil || ss.InRound() || ss.Round != 1 {
						t.Fatalf("cleanup published before round commit: sawPlan=%v session=%+v err=%v", sawPlan, ss, err)
					}
					if steps, err := e.st.Steps(ctx, s.ID); err != nil || len(steps) != 0 {
						t.Fatalf("published cleanup does not match storage: %+v %v", steps, err)
					}
					if lost && faults.hits(lostReply) != 1 {
						t.Fatal("lost commit reply was not injected")
					}
					waitFor(t, "round-end retry finished", func() bool { return !e.h.hasUnit(s.ID) })
					if faults.hits(deletions) != 1 {
						t.Fatal("round-end retry repeated the step deletion")
					}
					return
				case <-deadline:
					t.Fatal("no empty step list was published")
				}
			}
		})
	}
}

func TestStepCleanupAndRoundEndRollBackTogether(t *testing.T) {
	db, faults := openFaultDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("planner"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "planner"})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "done", Status: session.StepCompleted}); err != nil {
		t.Fatal(err)
	}
	putInRound(t, db, s.ID, 1, 0, session.PhaseRunning, "")
	faults.fail("DELETE FROM agent_steps", 1)
	finish := func() error {
		return e.st.InTx(ctx, func(tx *store.Tx) error {
			_, err := e.h.endRound(tx, s.ID, End{Round: 1, Reason: loop.EndNatural})
			return err
		})
	}
	if err := finish(); !errors.Is(err, errInjected) {
		t.Fatalf("expected cleanup fault: %v", err)
	}
	ss, err := e.st.Session(ctx, s.ID)
	if err != nil || !ss.InRound() {
		t.Fatalf("round ended despite failed cleanup: %+v %v", ss, err)
	}
	if steps, err := e.st.Steps(ctx, s.ID); err != nil || len(steps) != 1 {
		t.Fatalf("failed cleanup lost steps: %+v %v", steps, err)
	}
	if err := finish(); err != nil {
		t.Fatal(err)
	}
	if steps, err := e.st.Steps(ctx, s.ID); err != nil || len(steps) != 0 {
		t.Fatalf("retry did not clear completed steps: %+v %v", steps, err)
	}
}
