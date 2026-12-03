package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

const topic = "---\nname: Testing\ndescription: When running tests\ntype: feedback\n---\n\nUse the agreed test environment.\n"

func TestFileMemoryScopesAndRevisions(t *testing.T) {
	home, workspace, other := t.TempDir(), t.TempDir(), t.TempDir()
	s := &Store{Home: home, OcellusDir: func(id int64) string {
		if id == 1 {
			return workspace
		}
		return other
	}}
	if list, err := s.List(1); err != nil || len(list.Files) != 0 {
		t.Fatalf("empty: %+v %v", list, err)
	}
	saved, err := s.Save(1, "testing.md", topic, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(saved.Content, "modified:") {
		t.Fatal("missing modification timestamp")
	}
	if _, err := os.Stat(filepath.Join(workspace, "memory/testing.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(1, Index, "- [Testing](testing.md)\n", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(0, Index, "Global preference\n", ""); err != nil {
		t.Fatal(err)
	}
	context, _ := s.Context(1)
	if !strings.Contains(context, "Global preference") || !strings.Contains(context, "testing.md") || strings.Contains(context, "Use the agreed") {
		t.Fatalf("context must load only indexes: %s", context)
	}
	otherContext, _ := s.Context(2)
	if strings.Contains(otherContext, "[Testing]") {
		t.Fatal("workspace memory crossed scopes")
	}
	if _, err := s.Save(1, "testing.md", topic, "stale"); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale write: %v", err)
	}
	if err := s.Delete(1, "testing.md", saved.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(1, "testing.md", topic, saved.Revision); !errors.Is(err, ErrConflict) {
		t.Fatalf("deleted file recreated by stale editor: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workspace, "memory/testing.md")); !os.IsNotExist(err) {
		t.Fatal("stale save left an empty file")
	}
	if _, err := s.Save(1, "../escape.md", topic, ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("path escape: %v", err)
	}
}

func TestIndexBoundsAndFileToolWrites(t *testing.T) {
	lines := strings.Repeat("line\n", 201)
	prefix, clipped := Prefix(lines)
	if !clipped || strings.Count(prefix, "\n") != 200 {
		t.Fatal("line bound")
	}
	prefix, clipped = Prefix(strings.Repeat("记", MaxIndexBytes))
	if !clipped || len(prefix) > MaxIndexBytes || !utf8.ValidString(prefix) {
		t.Fatal("byte bound must preserve UTF-8")
	}
	dir := t.TempDir()
	s := &Store{Home: dir, OcellusDir: func(int64) string { return dir }}
	saved, err := s.Save(0, Index, lines, "")
	if err != nil || saved.Error == "" {
		t.Fatalf("oversized index should save with warning: %+v %v", saved, err)
	}
	if notice, err := s.AfterWrite(1, filepath.Join(dir, "memory", Index)); err != nil || !strings.Contains(notice, "exceeds") {
		t.Fatalf("file tool must remind of an oversized index after preserving write: %q %v", notice, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory", Index), []byte("large-index-prefix\n"+strings.Repeat("x", 2*1024*1024)), 0600); err != nil {
		t.Fatal(err)
	}
	if text, _ := s.Context(1); !strings.Contains(text, "large-index-prefix") || !strings.Contains(text, "MEMORY.md is truncated") {
		t.Fatalf("large index prefix: %.200s", text)
	}
	if err := os.WriteFile(filepath.Join(dir, "memory", "note.md"), []byte(topic), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.AfterWrite(1, filepath.Join(dir, "memory", "note.md")); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "memory", "note.md"))
	if err != nil || !strings.Contains(string(content), "modified:") {
		t.Fatalf("standard tool timestamp: %s %v", content, err)
	}
}

func TestTopicFrontmatterVariants(t *testing.T) {
	for _, content := range []string{
		"\xef\xbb\xbf" + topic,
		strings.ReplaceAll(topic, "\n", "\r\n"),
		"---\nname: Testing\ndescription: When running tests\ntype: feedback\n---",
	} {
		if f := describe("testing.md", content); f.Error != "" || f.Name != "Testing" || f.Type != "feedback" {
			t.Errorf("describe(%q) = %+v", content, f)
		}
		if got := stamp(content); !strings.HasPrefix(got, "---\nname: Testing\n") || !strings.Contains(got, "modified:") || strings.Contains(got, "\r") {
			t.Errorf("stamp(%q) = %q", content, got)
		}
	}
	missing := "Topic files need name, description and type in YAML frontmatter."
	if f := describe("testing.md", "---\n---\nbody"); f.Error == "" || f.Error == missing {
		t.Errorf("empty frontmatter should be checked field by field: %+v", f)
	}
	if f := describe("testing.md", "# Testing\n"); f.Error != missing {
		t.Errorf("no frontmatter: %+v", f)
	}
}

func TestMemoryRootRejectsSymlinkEscape(t *testing.T) {
	base, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(base, "memory")); err != nil {
		t.Skip(err)
	}
	s := &Store{Home: base}
	if _, err := s.Save(0, "note.md", topic, ""); err == nil {
		t.Fatal("memory API followed a symlink outside its scope")
	}
	if _, err := os.Stat(filepath.Join(outside, "note.md")); !os.IsNotExist(err) {
		t.Fatal("wrote outside memory scope")
	}
}

func TestSandboxMemoryScopes(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	sandboxed := true
	s := &Store{Home: home, OcellusDir: func(int64) string { return workspace }, GlobalEnabled: func(int64) bool { return !sandboxed },
		OcellusPath: func(id int64, rel string) string { return fmt.Sprintf("/session/%d/%s", id, rel) }}
	if _, err := s.Save(0, Index, "global-only-note\n", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Save(7, Index, "workspace-only-note\n", ""); err != nil {
		t.Fatal(err)
	}
	text, scopes := s.Context(7)
	if len(scopes) != 1 || scopes[0] != 7 || strings.Contains(text, "global-only-note") || !strings.Contains(text, "workspace-only-note") {
		t.Fatalf("sandbox context: %s %v", text, scopes)
	}
	if dirs := s.Directories(7); strings.Contains(dirs, s.Directory(0)) || dirs != "Workspace memory directory: /session/7/memory" {
		t.Fatalf("sandbox prompt advertises host global memory, or not the session's workspace memory path: %q", dirs)
	}
	if !strings.Contains(text, "Contents of /session/7/memory/MEMORY.md") {
		t.Fatalf("the index is announced at the session's path: %s", text)
	}
	globalFile := filepath.Join(s.Directory(0), Index)
	if err := s.CheckAccess(7, globalFile, false); err == nil {
		t.Fatal("global memory accessible")
	}
	if err := s.CheckAccess(7, home, true); err == nil {
		t.Fatal("recursive parent scan exposes global memory")
	}
	if err := s.CheckAccess(7, filepath.Join(s.Directory(7), Index), false); err != nil {
		t.Fatal(err)
	}
	alternateCase := filepath.Join(home, "MEMORY", Index)
	if _, err := os.Stat(alternateCase); err == nil {
		if err := s.CheckAccess(7, alternateCase, false); err == nil {
			t.Fatal("case-insensitive path bypassed scope")
		}
	}
	sandboxed = false
	text, scopes = s.Context(7)
	if len(scopes) != 2 || !strings.Contains(text, "global-only-note") {
		t.Fatal("local memory lost global scope")
	}
	if err := s.CheckAccess(7, globalFile, false); err != nil {
		t.Fatal(err)
	}
}

func TestSandboxMemoryDoesNotLoadAGlobalDirectoryAlias(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	s := &Store{Home: home, OcellusDir: func(int64) string { return workspace }, GlobalEnabled: func(int64) bool { return false }}
	if _, err := s.Save(0, Index, "global-only-note\n", ""); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(s.Directory(0), s.Directory(7)); err != nil {
		t.Skip(err)
	}
	text, _ := s.Context(7)
	if strings.Contains(text, "global-only-note") {
		t.Fatal("symlink loaded global memory")
	}
	if err := s.CheckAccess(7, filepath.Join(s.Directory(7), Index), false); err == nil {
		t.Fatal("symlink bypassed memory scope")
	}
}
