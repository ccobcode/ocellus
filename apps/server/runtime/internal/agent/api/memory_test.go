package api

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/memory"
)

func TestMemoryRoutesManageTheRuntimeFiles(t *testing.T) {
	home, workspace := t.TempDir(), t.TempDir()
	files := &memory.Store{Home: home, OcellusDir: func(int64) string { return workspace }}
	h := newHandler(t, Deps{Memories: files, LookupWorkspace: workspaces(7)})
	content := "---\nname: Test preference\ndescription: When testing\ntype: feedback\n---\nPrefer the test environment.\n"
	code, data, _ := apiCall(t, h, "PUT", "/memories/testing.md?workspace_id=7", map[string]string{"content": content})
	if code != 200 {
		t.Fatalf("create: %d %s", code, data)
	}
	file := dataAs[memory.File](t, data)
	if _, err := os.Stat(filepath.Join(workspace, "memory/testing.md")); err != nil {
		t.Fatal(err)
	}
	code, data, _ = apiCall(t, h, "GET", "/memories?workspace_id=7", nil)
	list := dataAs[memory.Listing](t, data)
	if code != 200 || len(list.Files) != 1 {
		t.Fatalf("list: %d %s", code, data)
	}
	code, _, _ = apiCall(t, h, "PUT", "/memories/testing.md?workspace_id=7", map[string]string{"content": content, "revision": "stale"})
	if code != 409 {
		t.Fatalf("stale update: %d", code)
	}
	code, _, _ = apiCall(t, h, "GET", "/memories?workspace_id=99", nil)
	if code != 404 {
		t.Fatalf("unknown workspace: %d", code)
	}
	code, _, _ = apiCall(t, h, "DELETE", "/memories/testing.md?workspace_id=7", map[string]string{"revision": file.Revision})
	if code != 200 {
		t.Fatalf("delete: %d", code)
	}
	if _, err := os.Stat(filepath.Join(workspace, "memory/testing.md")); !os.IsNotExist(err) {
		t.Fatal("delete did not reach file")
	}
	if _, err := files.Save(0, memory.Index, "Global note\n", ""); err != nil {
		t.Fatal(err)
	}
	code, data, _ = apiCall(t, h, "GET", "/memories", nil)
	if code != 200 || len(dataAs[memory.Listing](t, data).Files) != 1 {
		t.Fatalf("global list: %d %s", code, data)
	}
}
