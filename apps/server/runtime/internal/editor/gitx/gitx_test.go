package gitx

import "testing"

func TestParseStatusReadsBranchStagedChangedUntrackedConflictsAndIgnored(t *testing.T) {
	out := "# branch.oid 0123456789abcdef\x00# branch.head main\x00# branch.upstream origin/main\x00# branch.ab +2 -1\x00" +
		"1 M. N... 100644 100644 100644 aaa bbb staged.go\x00" +
		"1 .M N... 100644 100644 100644 aaa bbb changed.go\x00" +
		"1 MM N... 100644 100644 100644 aaa bbb both.go\x00" +
		"2 R. N... 100644 100644 100644 aaa bbb R100 new name.go\x00old name.go\x00" +
		"u UU N... 100644 100644 100644 100644 aaa bbb ccc conflict.go\x00" +
		"? notes/todo.md\x00" +
		"! dist/\x00! debug.log\x00"
	s := ParseStatus([]byte(out))
	if s.Branch != "main" || s.Upstream != "origin/main" || s.Ahead != 2 || s.Behind != 1 || s.Detached {
		t.Fatalf("branch: %+v", s)
	}
	if len(s.Staged) != 3 || s.Staged[0].Path != "staged.go" || s.Staged[2] != (Change{Path: "new name.go", Status: "R", Orig: "old name.go"}) {
		t.Fatalf("staged: %+v", s.Staged)
	}
	if len(s.Changes) != 2 || s.Changes[0].Path != "changed.go" || s.Changes[1].Path != "both.go" {
		t.Fatalf("changes: %+v", s.Changes)
	}
	if len(s.Conflicts) != 1 || s.Conflicts[0].Path != "conflict.go" || len(s.Untracked) != 1 || s.Untracked[0].Path != "notes/todo.md" {
		t.Fatalf("conflicts and untracked: %+v %+v", s.Conflicts, s.Untracked)
	}
	if len(s.Ignored) != 2 || s.Ignored[0] != "dist/" || s.Ignored[1] != "debug.log" {
		t.Fatalf("ignored: %+v", s.Ignored)
	}
	detached := ParseStatus([]byte("# branch.oid 0123456789abcdef\x00# branch.head (detached)\x00"))
	if !detached.Detached || detached.Branch != "0123456" {
		t.Fatalf("detached: %+v", detached)
	}
}
