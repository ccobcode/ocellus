package fstools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// Grep 的结果照 Claude Code: 缺省 files_with_matches (最新改过的在前), content 是 路径:行号:内容 (上下文行用 -, 不相连的段之间 --),
// count 是 路径:行数 加总数; head_limit (缺省 250, 0 不限) 与 offset 在三种模式里都按行或条翻页.
func TestGrepTool(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		"old.go":    "package old\n\nfunc Old() {}\n",
		"new.go":    "package new\n\nfunc New() {\n\treturn\n}\n",
		"notes.txt": "alpha\nFUNC one\nbeta\ngamma\nfunc two\n",
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	for name, age := range map[string]time.Duration{"old.go": 3 * time.Hour, "notes.txt": 2 * time.Hour, "new.go": time.Hour} {
		if err := os.Chtimes(filepath.Join(dir, name), now.Add(-age), now.Add(-age)); err != nil {
			t.Fatal(err)
		}
	}
	root, err := fsx.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, input, want string }{
		{"files with matches by default, newest first", `{"pattern":"func"}`, "Found 3 files\nnew.go\nnotes.txt\nold.go"},
		{"no files", `{"pattern":"nothing"}`, "No files found"},
		{"content", `{"pattern":"func","output_mode":"content","glob":"*.go"}`, "new.go:3:func New() {\nold.go:3:func Old() {}"},
		{"content without line numbers", `{"pattern":"^func","output_mode":"content","type":"go","-n":false}`, "new.go:func New() {\nold.go:func Old() {}"},
		{"content with context", `{"pattern":"alpha|two","output_mode":"content","path":"notes.txt","-B":1}`,
			"notes.txt:1:alpha\n--\nnotes.txt-4-gamma\nnotes.txt:5:func two"},
		{"context wins over -B", `{"pattern":"^beta$","output_mode":"content","path":"notes.txt","context":1,"-B":3}`,
			"notes.txt-2-FUNC one\nnotes.txt:3:beta\nnotes.txt-4-gamma"},
		{"-C is context", `{"pattern":"gamma","output_mode":"content","path":"notes.txt","-C":1}`,
			"notes.txt-3-beta\nnotes.txt:4:gamma\nnotes.txt-5-func two"},
		{"separator between files with context", `{"pattern":"^func","output_mode":"content","type":"go","-A":1}`,
			"new.go:3:func New() {\nnew.go-4-\treturn\n--\nold.go:3:func Old() {}"},
		{"ignore case", `{"pattern":"func","output_mode":"content","path":"notes.txt","-i":true}`, "notes.txt:2:FUNC one\nnotes.txt:5:func two"},
		{"only matching", `{"pattern":"[A-Z][a-z]+\\(","output_mode":"content","-o":true}`, "new.go:3:New(\nold.go:3:Old("},
		{"multiline", `{"pattern":"New\\(\\) \\{\\s+return","output_mode":"content","multiline":true}`, "new.go:3:func New() {\nnew.go:4:\treturn"},
		{"no match in content", `{"pattern":"nothing","output_mode":"content"}`, "No matches found"},
		{"count", `{"pattern":"func","output_mode":"count","-i":true}`, "new.go:1\nnotes.txt:2\nold.go:1\nFound 4 total occurrences across 3 files."},
		{"count with no match", `{"pattern":"nothing","output_mode":"count"}`, "No matches found\nFound 0 total occurrences across 0 files."},
		{"head_limit and offset on files", `{"pattern":"func","head_limit":1,"offset":1}`, "Found 1 file limit: 1, offset: 1\nnotes.txt"},
		{"head_limit on content", `{"pattern":"a","output_mode":"content","path":"notes.txt","head_limit":2}`,
			"notes.txt:1:alpha\nnotes.txt:3:beta\n[Showing results with pagination = limit: 2]"},
		{"offset on content", `{"pattern":"a","output_mode":"content","path":"notes.txt","offset":2}`,
			"notes.txt:4:gamma\n[Showing results with pagination = offset: 2]"},
		{"head_limit on count", `{"pattern":"func","output_mode":"count","head_limit":2}`,
			"new.go:1\nnotes.txt:1\nFound 3 total occurrences across 3 files. with pagination = limit: 2"},
		{"head_limit 0 is unlimited", `{"pattern":"func","head_limit":0}`, "Found 3 files\nnew.go\nnotes.txt\nold.go"},
		{"offset past the end", `{"pattern":"func","offset":5}`, "No entries at this offset. [Showing results with pagination = offset: 5]"},
	} {
		t.Run(c.name, func(t *testing.T) {
			res := call(t, context.Background(), "Grep", c.input, root)
			if res.IsError || res.Output != c.want {
				t.Fatalf("got\n%s\nwant\n%s", res.Output, c.want)
			}
		})
	}
	res := call(t, context.Background(), "Grep", `{"pattern":"x","type":"cobol"}`, root)
	if !res.IsError || !strings.Contains(res.Output, `unknown file type "cobol"`) || !strings.Contains(res.Output, "Use glob") {
		t.Fatalf("an unknown type is an error that points to glob: %+v", res)
	}
}

// Grep 的参数名同 Claude Code, 选项取值与非负的约束写在 schema 里.
func TestGrepSchema(t *testing.T) {
	var s struct {
		Properties map[string]struct {
			Type    string   `json:"type"`
			Enum    []string `json:"enum"`
			Minimum *float64 `json:"minimum"`
		} `json:"properties"`
		Required []string `json:"required"`
	}
	if err := json.Unmarshal(grepFiles().Schema, &s); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"pattern", "path", "glob", "output_mode", "-B", "-A", "-C", "context", "-n", "-i", "-o", "type", "head_limit", "offset", "multiline"} {
		if _, ok := s.Properties[k]; !ok {
			t.Errorf("missing parameter %s", k)
		}
	}
	if len(s.Properties) != 15 || strings.Join(s.Required, ",") != "pattern" || strings.Join(s.Properties["output_mode"].Enum, ",") != "content,files_with_matches,count" ||
		s.Properties["head_limit"].Minimum == nil || s.Properties["-n"].Type != "boolean" || s.Properties["-A"].Type != "integer" {
		t.Fatalf("schema: %+v", s)
	}
}
