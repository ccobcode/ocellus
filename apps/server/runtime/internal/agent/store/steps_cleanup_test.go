package store

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

func TestClearCompletedStepsIsAllOrNothingAndSessionScoped(t *testing.T) {
	for _, statuses := range [][]string{
		nil,
		{session.StepCompleted, session.StepCompleted},
		{session.StepCompleted, session.StepPending},
		{session.StepCompleted, session.StepInProgress},
	} {
		name := "empty"
		if len(statuses) > 0 {
			name = statuses[1]
		}
		t.Run(name, func(t *testing.T) {
			st, ctx := testStore(t), context.Background()
			s, other := &session.Session{WorkspaceID: 1, Role: "agent"}, &session.Session{WorkspaceID: 1, Role: "agent"}
			for _, item := range []*session.Session{s, other} {
				if err := st.CreateSession(ctx, item); err != nil {
					t.Fatal(err)
				}
			}
			for _, status := range statuses {
				if err := st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "step", Status: status}); err != nil {
					t.Fatal(err)
				}
			}
			if len(statuses) > 1 {
				if err := st.UpdateStep(ctx, s.ID, 1, StepPatch{AddBlocks: []int{2}, Metadata: map[string]any{"keep": true}}); err != nil {
					t.Fatal(err)
				}
			}
			if err := st.CreateStep(ctx, &session.Step{SessionID: other.ID, Subject: "other", Status: session.StepCompleted}); err != nil {
				t.Fatal(err)
			}
			before, err := st.Steps(ctx, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			var commits []Commit
			st.Observe(func(c Commit) { commits = append(commits, c) })
			clear := func() error {
				return st.InTx(ctx, func(tx *Tx) error {
					if _, err := tx.Session(ctx, s.ID); err != nil {
						return err
					}
					return tx.ClearCompletedSteps(ctx, s.ID)
				})
			}
			if err := clear(); err != nil {
				t.Fatal(err)
			}
			got, err := st.Steps(ctx, s.ID)
			if err != nil {
				t.Fatal(err)
			}
			completed := len(statuses) > 0 && statuses[1] == session.StepCompleted
			if completed {
				if len(got) != 0 || len(commits) != 1 || commits[0].Changed[s.ID]&AspectSteps == 0 {
					t.Fatalf("completed list or publication: steps=%+v commits=%+v", got, commits)
				}
				if _, err := st.Step(ctx, s.ID, 1); !errors.Is(err, ErrNotFound) {
					t.Fatalf("deleted step remains readable: %v", err)
				}
			} else if !reflect.DeepEqual(got, before) || len(commits) != 0 {
				t.Fatalf("unchanged list was modified: before=%+v after=%+v commits=%+v", before, got, commits)
			}
			otherSteps, err := st.Steps(ctx, other.ID)
			if err != nil || len(otherSteps) != 1 {
				t.Fatalf("other session changed: %+v %v", otherSteps, err)
			}
			count := len(commits)
			if err := clear(); err != nil || len(commits) != count {
				t.Fatalf("repeat cleanup is not a no-op: %v %+v", err, commits)
			}
			next := &session.Step{SessionID: s.ID, Subject: "next"}
			if err := st.CreateStep(ctx, next); err != nil || next.ID != len(statuses)+1 {
				t.Fatalf("step ID was reused: %+v %v", next, err)
			}
		})
	}
}

func TestClearCompletedStepsRollsBackWithoutPublishing(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateStep(ctx, &session.Step{SessionID: s.ID, Subject: "done", Status: session.StepCompleted}); err != nil {
		t.Fatal(err)
	}
	published := false
	st.Observe(func(Commit) { published = true })
	abort := errors.New("abort round end")
	err := st.InTx(ctx, func(tx *Tx) error {
		if _, err := tx.Session(ctx, s.ID); err != nil {
			return err
		}
		if err := tx.ClearCompletedSteps(ctx, s.ID); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) || published {
		t.Fatalf("rollback published a change: %v %v", err, published)
	}
	steps, err := st.Steps(ctx, s.ID)
	if err != nil || len(steps) != 1 || steps[0].Status != session.StepCompleted {
		t.Fatalf("rollback lost the completed list: %+v %v", steps, err)
	}
}
