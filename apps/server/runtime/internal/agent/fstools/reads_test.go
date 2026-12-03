package fstools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

const (
	notRead  = "File has not been read yet. Read it first before writing to it."
	modified = "File has been modified since read, either by the user or by a linter. Read it again before attempting to write it."
)

// Write 与 Edit 先读后写 (同 Claude Code): 改已有文件之前本会话要读过它, 读过之后文件不能被别人改过; 新建不用读, 自己写下的算读过.
func TestWriteAndEditRequireAFreshRead(t *testing.T) {
	ctx := context.Background()
	write := func(name string) string { return `{"file_path":"` + name + `","content":"new\n"}` }
	edit := func(name string) string { return `{"file_path":"` + name + `","old_string":"old","new_string":"new"}` }
	for _, c := range []struct {
		name    string
		prepare func(t *testing.T, ws testWS)
		input   string
		tool    string
		want    string // 空表示应当成功
	}{
		{"write without a read", nil, write("a.txt"), "Write", notRead},
		{"edit without a read", nil, edit("a.txt"), "Edit", notRead},
		{"write after a read", read("a.txt"), write("a.txt"), "Write", ""},
		{"edit after a read", read("a.txt"), edit("a.txt"), "Edit", ""},
		{"a partial read counts", readWith(`{"file_path":"a.txt","offset":2,"limit":1}`), edit("a.txt"), "Edit", ""},
		{"a read through another spelling counts", readAbs("a.txt"), edit("a.txt"), "Edit", ""},
		{"a read through a symbolic link counts", func(t *testing.T, ws testWS) {
			if err := os.Symlink(ws.root.Dir, filepath.Join(ws.root.Dir, "link")); err != nil {
				t.Fatal(err)
			}
			read("link/a.txt")(t, ws)
		}, edit("a.txt"), "Edit", ""},
		{"another session's read does not count", func(t *testing.T, ws testWS) {
			callAs(t, ctx, 2, "Read", `{"file_path":"a.txt"}`, ws)
		}, edit("a.txt"), "Edit", notRead},
		{"changed by someone else after the read", func(t *testing.T, ws testWS) {
			read("a.txt")(t, ws)
			if err := os.WriteFile(filepath.Join(ws.root.Dir, "a.txt"), []byte("old\nchanged\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, edit("a.txt"), "Edit", modified},
		{"write over a file changed after the read", func(t *testing.T, ws testWS) {
			read("a.txt")(t, ws)
			if err := os.WriteFile(filepath.Join(ws.root.Dir, "a.txt"), []byte("changed\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, write("a.txt"), "Write", modified},
		{"a new file needs no read", nil, write("sub/fresh.txt"), "Write", ""},
		{"writing again after an own write", func(t *testing.T, ws testWS) {
			mustOK(t, callIn(t, ctx, "Write", write("sub/fresh.txt"), ws))
		}, `{"file_path":"sub/fresh.txt","content":"again\n"}`, "Write", ""},
		{"editing after an own write", func(t *testing.T, ws testWS) {
			mustOK(t, callIn(t, ctx, "Write", `{"file_path":"b.txt","content":"old\n"}`, ws))
		}, edit("b.txt"), "Edit", ""},
		{"editing after an own edit", func(t *testing.T, ws testWS) {
			read("a.txt")(t, ws)
			mustOK(t, callIn(t, ctx, "Edit", `{"file_path":"a.txt","old_string":"line","new_string":"LINE"}`, ws))
		}, edit("a.txt"), "Edit", ""},
		{"an image read counts", func(t *testing.T, ws testWS) {
			png := "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"
			if err := os.WriteFile(filepath.Join(ws.root.Dir, "a.png"), []byte(png), 0o644); err != nil {
				t.Fatal(err)
			}
			read("a.png")(t, ws)
		}, write("a.png"), "Write", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			ws := testWS{root: editRoot(t, map[string]string{"a.txt": "old\nline\n"})}
			if c.prepare != nil {
				c.prepare(t, ws)
			}
			before, _ := os.ReadFile(filepath.Join(ws.root.Dir, "a.txt"))
			res := callIn(t, ctx, c.tool, c.input, ws)
			if c.want == "" {
				mustOK(t, res)
				return
			}
			if !res.IsError || res.Output != c.want {
				t.Fatalf("got %+v, want %q", res, c.want)
			}
			if after, _ := os.ReadFile(filepath.Join(ws.root.Dir, "a.txt")); string(after) != string(before) {
				t.Fatalf("a refused write changed the file: %q -> %q", before, after)
			}
		})
	}
}

// Read 与写成功的 Write, Edit 在结果里带上看到的文件 (符号链接解开之后的路径, 整份内容的摘要); 被拒绝的不带.
func TestResultsCarryTheSeenFile(t *testing.T) {
	ctx := context.Background()
	ws := testWS{root: editRoot(t, map[string]string{"a.txt": "old\nline\n"})}
	want := fsx.Spot{Root: ws.root, Dir: ws.root.Dir, Rel: "a.txt"}.Path()
	refused := callAs(t, ctx, 3, "Edit", `{"file_path":"a.txt","old_string":"old","new_string":"new"}`, ws)
	if !refused.IsError || refused.Seen != nil {
		t.Fatalf("a refused edit sees nothing: %+v", refused)
	}
	for _, c := range []struct{ tool, input, content string }{
		{"Read", `{"file_path":"a.txt","limit":1}`, "old\nline\n"},
		{"Edit", `{"file_path":"a.txt","old_string":"old","new_string":"new"}`, "new\nline\n"},
		{"Write", `{"file_path":"a.txt","content":"w\n"}`, "w\n"},
	} {
		res := callAs(t, ctx, 3, c.tool, c.input, ws)
		mustOK(t, res)
		if res.Seen == nil || res.Seen.Path != want || res.Seen.Sum != fsx.SumOf([]byte(c.content)).Hex() {
			t.Fatalf("%s: seen %+v, want %s of %q", c.tool, res.Seen, want, c.content)
		}
	}
}

func read(name string) func(t *testing.T, ws testWS) { return readWith(`{"file_path":"` + name + `"}`) }

func readWith(input string) func(t *testing.T, ws testWS) {
	return func(t *testing.T, ws testWS) {
		t.Helper()
		mustOK(t, callIn(t, context.Background(), "Read", input, ws))
	}
}

// readAbs 用工作空间目录的绝对路径读.
func readAbs(name string) func(t *testing.T, ws testWS) {
	return func(t *testing.T, ws testWS) {
		t.Helper()
		read(strings.ReplaceAll(filepath.Join(ws.root.Dir, name), `\`, `/`))(t, ws)
	}
}

func mustOK(t *testing.T, res tool.Result) {
	t.Helper()
	if res.IsError {
		t.Fatalf("%+v", res)
	}
}
