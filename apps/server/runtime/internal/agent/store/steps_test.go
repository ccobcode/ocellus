package store

import (
	"context"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

func TestStepPatchesAndDeletionKeepTheListConsistent(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	a, b := &session.Step{SessionID: s.ID, Subject: "a", Metadata: map[string]any{"keep": true, "remove": true}}, &session.Step{SessionID: s.ID, Subject: "b"}
	for _, item := range []*session.Step{a, b} {
		if err := st.CreateStep(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	owner, description := "worker", "new details"
	var wg sync.WaitGroup
	for _, patch := range []StepPatch{{Owner: &owner, AddBlocks: []int{b.ID}}, {Description: &description, Metadata: map[string]any{"remove": nil, "new": "value"}}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.UpdateStep(ctx, s.ID, a.ID, patch); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := st.Step(ctx, s.ID, a.ID)
	if err != nil || got.Owner != owner || got.Description != description || got.Metadata["keep"] != true || got.Metadata["new"] != "value" || len(got.Metadata) != 2 || len(got.Blocks) != 1 {
		t.Fatalf("patches lost data: %+v %v", got, err)
	}
	if err := st.DeleteStep(ctx, s.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	got, _ = st.Step(ctx, s.ID, a.ID)
	if len(got.Blocks) != 0 {
		t.Fatalf("dangling dependency: %+v", got)
	}
	c := &session.Step{SessionID: s.ID, Subject: "c"}
	if err := st.CreateStep(ctx, c); err != nil || c.ID <= b.ID {
		t.Fatalf("deleted id reused: %+v %v", c, err)
	}
	if err := st.UpdateStep(ctx, s.ID, a.ID, StepPatch{AddBlockedBy: []int{c.ID, 99}}); err == nil {
		t.Fatal("missing dependency accepted")
	}
	got, _ = st.Step(ctx, s.ID, c.ID)
	if len(got.Blocks) != 0 {
		t.Fatalf("failed update left half a link: %+v", got)
	}
}

func TestGeneratedTitleDoesNotOverrideManualOrNewerTitles(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "worker", Title: "seed"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.SetGeneratedTitle(ctx, s.ID, "new", 4); err != nil || !changed {
		t.Fatalf("generated title: %v %v", changed, err)
	}
	if changed, err := st.SetGeneratedTitle(ctx, s.ID, "old", 2); err != nil || changed {
		t.Fatalf("stale title: %v %v", changed, err)
	}
	if err := st.SetTitle(ctx, s.ID, "manual"); err != nil {
		t.Fatal(err)
	}
	if changed, err := st.SetGeneratedTitle(ctx, s.ID, "late", 8); err != nil || changed {
		t.Fatalf("manual title overwritten: %v %v", changed, err)
	}
	got, err := st.Session(ctx, s.ID)
	if err != nil || got.Title != "manual" || !got.TitleManual {
		t.Fatalf("manual title: %+v %v", got, err)
	}
}
