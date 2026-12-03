package runstore

import (
	"context"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// 列团队的读接口每次都确保一遍团队: 什么也没变时不写也不报团队变了, 名称或说明变了才写并报; team id 始终不变.
func TestEnsureTeamReportsOnlyWhenTheTeamChanges(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.Open(t))
	if err != nil {
		t.Fatal(err)
	}
	facts := 0
	st.Observe(func(c store.Commit) { facts += len(c.Facts) })
	rs := New(st)
	p := EnsureTeamParams{WorkspaceID: 7, Name: "Flow", AutomatorID: "x:flow", Description: "first"}

	created, err := rs.EnsureTeam(ctx, p)
	if err != nil || facts != 1 {
		t.Fatalf("creating the team reports once: facts=%d err=%v", facts, err)
	}
	again, err := rs.EnsureTeam(ctx, p)
	if err != nil || facts != 1 || again.ID != created.ID || !again.UpdatedAt.Equal(created.UpdatedAt) {
		t.Fatalf("ensuring an unchanged team neither writes nor reports: facts=%d err=%v team=%+v", facts, err, again)
	}
	p.Description = "second"
	changed, err := rs.EnsureTeam(ctx, p)
	if err != nil || facts != 2 || changed.ID != created.ID || changed.Description != "second" {
		t.Fatalf("a changed description is written and reported: facts=%d err=%v team=%+v", facts, err, changed)
	}
}
