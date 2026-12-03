package workspace

import (
	"testing"
)

// 须知去掉首尾空白; 没有覆盖或只有空白时为空.
func TestWorkspaceNote(t *testing.T) {
	s := func(v string) *string { return &v }
	var o EnvironmentOverrides
	o.SetWorkspace(7, EnvironmentOverride{Prompt: s("  先读 README\n")})
	if got := o.Note(7); got != "先读 README" {
		t.Fatalf("须知: %q", got)
	}
	o.SetWorkspace(7, EnvironmentOverride{Prompt: s(" \n")})
	if got := o.Note(7); got != "" {
		t.Fatalf("空白须知: %q", got)
	}
	if got := o.Note(8); got != "" {
		t.Fatalf("没有覆盖的工作空间: %q", got)
	}
}
