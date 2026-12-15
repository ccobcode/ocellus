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
	prompt := projectInstructions([]string{child, root}, false)
	if strings.Count(prompt, "root rules") != 1 || strings.Index(prompt, "root rules") > strings.Index(prompt, "client rules") || strings.Contains(prompt, "ignored") {
		t.Fatalf("instruction order or alias: %s", prompt)
	}
	write(filepath.Join(child, "AGENTS.md"), "updated client rules")
	if !strings.Contains(projectInstructions([]string{child}, false), "updated client rules") {
		t.Fatal("rules were cached after editing")
	}
	// 托管目录 (bounded) 不越过自身向上找 Git 根: 运行时目录在宿主仓库里时不带入宿主的 AGENTS.md
	if got := projectInstructions([]string{child}, true); strings.Contains(got, "root rules") || !strings.Contains(got, "updated client rules") {
		t.Fatalf("bounded walk left the directory: %q", got)
	}
	plain := t.TempDir()
	write(filepath.Join(plain, "AGENT.md"), "not supported")
	if got := projectInstructions([]string{plain}, false); got != "" {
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
	if got := projectInstructions([]string{dir}, false); got != "" {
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
	if got := projectInstructions([]string{dir}, false); !strings.Contains(got, "linked rules") {
		t.Fatalf("AGENTS.md linked inside its directory was not loaded: %q", got)
	}
}
