package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectInstructionsFollowDirectoryScopeAndOnlyAGENTS(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "client")
	for _, dir := range []string{filepath.Join(root, ".git"), child} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(root, "AGENTS.md"), "root rules")
	write(filepath.Join(child, "AGENTS.md"), "client rules")
	write(filepath.Join(child, "AGENT.md"), "ignored singular")
	write(filepath.Join(child, "AGENTS.override.md"), "ignored alias")
	prompt := projectInstructions([]string{child, root})
	if strings.Count(prompt, "root rules") != 1 || strings.Index(prompt, "root rules") > strings.Index(prompt, "client rules") || strings.Contains(prompt, "ignored") {
		t.Fatalf("instruction order or alias: %s", prompt)
	}
	write(filepath.Join(child, "AGENTS.md"), "updated client rules")
	if !strings.Contains(projectInstructions([]string{child}), "updated client rules") {
		t.Fatal("rules were cached after editing")
	}
	plain := t.TempDir()
	write(filepath.Join(plain, "AGENT.md"), "not supported")
	if got := projectInstructions([]string{plain}); got != "" {
		t.Fatalf("AGENT.md was loaded: %q", got)
	}
}

// AGENTS.md is read like project Skills (fsx.DirFS): a symlink inside its directory is followed, one leading out of it is not.
func TestProjectInstructionsStayInsideTheirDirectory(t *testing.T) {
	outside, dir := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.md"), []byte("host secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions([]string{dir}); got != "" {
		t.Fatalf("AGENTS.md linked outside its directory was loaded: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "rules.md"), []byte("linked rules"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("rules.md", filepath.Join(dir, "AGENTS.md")); err != nil {
		t.Fatal(err)
	}
	if got := projectInstructions([]string{dir}); !strings.Contains(got, "linked rules") {
		t.Fatalf("AGENTS.md linked inside its directory was not loaded: %q", got)
	}
}
