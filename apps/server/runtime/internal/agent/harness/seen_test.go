package harness

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// fileWorkspaces 让每个工作空间都是目录 dir (本机执行): 文件工具与 @ 文件引用在它里面.
type fileWorkspaces struct {
	testWorkspaces
	dir string
}

func (w fileWorkspaces) Open(context.Context, int64) (tool.Workspace, error) {
	root, err := fsx.New(w.dir)
	return rootEnv{root: root}, err
}

func (w fileWorkspaces) Files(context.Context, int64, bool) (fsx.FS, error) {
	r, err := fsx.New(w.dir)
	if err != nil {
		return nil, err
	}
	return r, nil
}
func (w fileWorkspaces) OcellusRoot(context.Context, int64, bool) (*fsx.Root, error) {
	return fsx.New(w.dir)
}
func (w fileWorkspaces) OcellusPath(_ int64, rel string) string {
	return filepath.Join(w.dir, filepath.FromSlash(rel))
}

// fileHarness 是带真的文件工具 (Read, Write, Edit) 的 Harness, 工作空间是目录 dir.
func fileHarness(t *testing.T, st *store.Store, dir string, m ModelPort) *env {
	t.Helper()
	reg := builtinRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	h, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: testCatalog{"coder": mkRole("coder", "Read", "Write", "Edit")}, Model: m,
		Workspaces: fileWorkspaces{dir: dir}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return &env{h: h, st: st}
}

// batch 是模型一次给出的一批工具调用: 每项是工具名与入参.
func batch(calls ...[2]string) loop.Reply {
	r := loop.Reply{Stop: "tool_use"}
	for i, c := range calls {
		r.Parts = append(r.Parts, loop.Part{Type: "tool_call", ToolUseID: "c" + string(rune('a'+i)), Name: c[0], Input: json.RawMessage(c[1])})
	}
	return r
}

func edit(name string) [2]string {
	return [2]string{"Edit", `{"file_path":"` + name + `","old_string":"old","new_string":"new"}`}
}

func readOf(name string) [2]string { return [2]string{"Read", `{"file_path":"` + name + `"}`} }

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func fileText(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// 先读后写看的是会话自己的记录 (落库的工具结果与 @ 引用), 不是进程内存: 读过之后重启 (同一个库上的新 Harness), 接着改照常;
// 读过之后被别人改过的照样拒绝, 新建文件不用读.
func TestFileReadsSurviveARestart(t *testing.T) {
	ctx := context.Background()
	db := openDB(t)
	st, err := store.Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "old\n", "b.txt": "old\n", "m.txt": "old\n"})
	first := fileHarness(t, st, dir, &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return batch(readOf("a.txt"), readOf("b.txt")), nil
		}
		return text("read"), nil
	}})
	s, err := first.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "coder", Input: "look at @{file:m.txt}"})
	if err != nil {
		t.Fatal(err)
	}
	first.waitRoundsDone(t, s.ID, 1)
	if err := first.h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, dir, map[string]string{"b.txt": "old\nchanged by the user\n"})

	second := fileHarness(t, st, dir, &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 2 {
			return batch(edit("a.txt"), edit("b.txt"), edit("m.txt"), [2]string{"Write", `{"file_path":"c.txt","content":"fresh\n"}`}), nil
		}
		return text("done"), nil
	}})
	if err := second.h.Recover(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := second.h.Send(ctx, s.ID, SendParams{Text: "continue"}); err != nil {
		t.Fatal(err)
	}
	second.waitRoundsDone(t, s.ID, 2)
	if got := fileText(t, dir, "a.txt"); got != "new\n" {
		t.Errorf("a read before the restart counts: %q\n%s", got, second.historyText(t, s.ID))
	}
	if got := fileText(t, dir, "m.txt"); got != "new\n" {
		t.Errorf("a file mentioned with @ counts as read: %q\n%s", got, second.historyText(t, s.ID))
	}
	if got := fileText(t, dir, "b.txt"); got != "old\nchanged by the user\n" {
		t.Errorf("a file changed since the read is not written: %q", got)
	}
	if got := fileText(t, dir, "c.txt"); got != "fresh\n" {
		t.Errorf("a new file needs no read: %q", got)
	}
	if h := second.historyText(t, s.ID); !strings.Contains(h, "result File has been modified since read, either by the user or by a linter. Read it again before attempting to write it.") {
		t.Errorf("the edit of b.txt is refused with Claude Code's sentence:\n%s", h)
	}
}

// 同一批里的调用 (结果整批落库): 在这次调用开始之前跑完的 Read 算读过, 排在后面的不算 (同 Claude Code).
func TestAReadEarlierInTheSameBatchCounts(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, openDB(t))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"a.txt": "old\n", "d.txt": "old\n"})
	e := fileHarness(t, st, dir, &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return batch(edit("d.txt"), readOf("a.txt"), readOf("d.txt"), edit("a.txt")), nil
		}
		return text("done"), nil
	}})
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "coder", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	if got := fileText(t, dir, "a.txt"); got != "new\n" {
		t.Errorf("the Read that finished before the Edit counts: %q\n%s", got, e.historyText(t, s.ID))
	}
	if got := fileText(t, dir, "d.txt"); got != "old\n" {
		t.Errorf("the Read after the Edit does not count: %q", got)
	}
	if h := e.historyText(t, s.ID); !strings.Contains(h, "result File has not been read yet. Read it first before writing to it.") {
		t.Errorf("the edit of d.txt is refused with Claude Code's sentence:\n%s", h)
	}
}
