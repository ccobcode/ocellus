package fstools

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

const grepHeadLimit = 250

var grepTypes = map[string]string{
	"c":          "*.{c,h}",
	"cpp":        "*.{cc,cpp,cxx,hh,hpp,hxx,h,inl}",
	"cs":         "*.cs",
	"csharp":     "*.cs",
	"css":        "*.{css,scss}",
	"dart":       "*.dart",
	"docker":     "*Dockerfile*",
	"elixir":     "*.{ex,exs,eex,heex}",
	"go":         "*.go",
	"html":       "*.{htm,html,ejs}",
	"java":       "*.{java,jsp,jspx,properties}",
	"js":         "*.{js,jsx,mjs,cjs,vue}",
	"json":       "*.json",
	"kotlin":     "*.{kt,kts}",
	"lua":        "*.lua",
	"make":       "{Makefile,makefile,GNUmakefile,*.mk,*.mak}",
	"markdown":   "*.{md,markdown,mdx}",
	"md":         "*.{md,markdown,mdx}",
	"php":        "*.{php,phtml}",
	"proto":      "*.proto",
	"py":         "*.{py,pyi}",
	"ruby":       "{*.rb,*.rake,*.gemspec,Gemfile,Rakefile}",
	"rust":       "*.rs",
	"scala":      "*.{scala,sbt}",
	"sh":         "*.{sh,bash,zsh,ksh}",
	"sql":        "*.{sql,psql}",
	"swift":      "*.swift",
	"toml":       "*.toml",
	"ts":         "*.{ts,tsx,mts,cts}",
	"txt":        "*.txt",
	"typescript": "*.{ts,tsx,mts,cts}",
	"vue":        "*.vue",
	"xml":        "*.{xml,xsd,xsl,xslt}",
	"yaml":       "*.{yaml,yml}",
}

type grepInput struct {
	Pattern    string `json:"pattern" jsonschema:"The regular expression pattern to search for in file contents"`
	Path       string `json:"path,omitempty" jsonschema:"File or directory to search in. Defaults to the default working directory."`
	Glob       string `json:"glob,omitempty" jsonschema:"Glob pattern to filter files (e.g. \"*.js\", \"*.{ts,tsx}\")"`
	OutputMode string `json:"output_mode,omitempty" jsonschema:"Output mode: \"content\" shows matching lines (supports -A/-B/-C context, -n line numbers, head_limit), \"files_with_matches\" shows file paths (supports head_limit), \"count\" shows match counts (supports head_limit). Defaults to \"files_with_matches\"."`
	Before     *int   `json:"-B,omitempty" jsonschema:"Number of lines to show before each match. Requires output_mode: \"content\", ignored otherwise."`
	After      *int   `json:"-A,omitempty" jsonschema:"Number of lines to show after each match. Requires output_mode: \"content\", ignored otherwise."`
	C          *int   `json:"-C,omitempty" jsonschema:"Alias for context."`
	Context    *int   `json:"context,omitempty" jsonschema:"Number of lines to show before and after each match. Requires output_mode: \"content\", ignored otherwise."`
	Numbers    *bool  `json:"-n,omitempty" jsonschema:"Show line numbers in output. Requires output_mode: \"content\", ignored otherwise. Defaults to true."`
	IgnoreCase bool   `json:"-i,omitempty" jsonschema:"Case insensitive search"`
	Only       bool   `json:"-o,omitempty" jsonschema:"Print only the matched (non-empty) parts of each matching line, one match per output line. Requires output_mode: \"content\", ignored otherwise. Defaults to false."`
	Type       string `json:"type,omitempty" jsonschema:"File type to search. Common types: js, py, rust, go, java, etc. An unknown type is an error; use glob for other files."`
	HeadLimit  *int   `json:"head_limit,omitempty" jsonschema:"Limit output to first N lines/entries, equivalent to \"| head -N\". Works across all output modes: content (limits output lines), files_with_matches (limits file paths), count (limits count entries). Defaults to 250 when unspecified. Pass 0 for unlimited (use sparingly — large result sets waste context)."`
	Offset     int    `json:"offset,omitempty" jsonschema:"Skip first N lines/entries before applying head_limit, equivalent to \"| tail -n +N | head -N\". Works across all output modes. Defaults to 0."`
	Multiline  bool   `json:"multiline,omitempty" jsonschema:"Enable multiline mode where . matches newlines and patterns can span lines. Default: false."`
}

func (grepInput) RefineSchema(s *jsonschema.Schema) {
	s.Properties["output_mode"].Enum = []any{"content", "files_with_matches", "count"}
	for _, k := range []string{"-B", "-A", "-C", "context", "head_limit", "offset"} {
		s.Properties[k].Minimum = jsonschema.Ptr(0.0)
	}
}

func grepFiles() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Grep",
		Description: "Content search with Go regular expressions. Prefer this over `grep`/`rg` via Bash.\n" +
			"- Full regex syntax (e.g. \"log.*Error\", \"function\\s+\\w+\"). Go RE2 syntax, not ripgrep: no lookaround or backreferences.\n" +
			"- Filter with `glob` (e.g. \"**/*.tsx\") or `type` (e.g. \"js\", \"py\", \"rust\").\n" +
			"- `output_mode`: \"content\" (matching lines), \"files_with_matches\" (paths only, newest first, default), or \"count\".\n" +
			"- `multiline: true` for patterns that span lines.\n" +
			"- " + searchScope,
		ReadOnly: true,
	}, func(ctx context.Context, env tool.Env, a grepInput) tool.Result {
		at, err := workspace.Reach(env.Workspace(), a.Path)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		mode := cmp.Or(a.OutputMode, "files_with_matches")
		o := fsx.GrepOptions{Pattern: a.Pattern, Path: at.Rel, IgnoreCase: a.IgnoreCase, Multiline: a.Multiline,
			Lines: mode == "content", OnlyMatching: a.Only, GitIgnore: true}
		if a.Glob != "" {
			o.Globs = append(o.Globs, a.Glob)
		}
		if a.Type != "" {
			g, ok := grepTypes[a.Type]
			if !ok {
				return tool.Errorf("unknown file type %q; known types: %s. Use glob for other files (e.g. \"*.%s\")",
					a.Type, strings.Join(slices.Sorted(maps.Keys(grepTypes)), ", "), a.Type)
			}
			o.Globs = append(o.Globs, g)
		}
		switch {
		case a.Context != nil:
			o.Before, o.After = *a.Context, *a.Context
		case a.C != nil:
			o.Before, o.After = *a.C, *a.C
		default:
			o.Before, o.After = deref(a.Before), deref(a.After)
		}
		files, notice, err := at.Root.Grep(ctx, o)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		limit := grepHeadLimit
		if a.HeadLimit != nil {
			limit = *a.HeadLimit
		}
		pg := paging{limit: limit, offset: a.Offset, budget: env.OutputLimit() - outputReserve}
		var out string
		switch mode {
		case "content":
			out = grepContent(files, at, o.Before > 0 || o.After > 0, a.Numbers == nil || *a.Numbers, pg)
		case "count":
			out = grepCount(files, at, pg)
		default:
			out = grepPaths(files, at, pg)
		}
		return tool.Text(withNotice(out, notice))
	})
}

func deref(n *int) int {
	if n == nil {
		return 0
	}
	return *n
}

type paging struct{ limit, offset, budget int }

// page 按 offset, limit 与字符预算分页并返回续翻提示 (limit/offset).
func (pg paging) page(rows []string) ([]string, string) {
	rows = rows[min(pg.offset, len(rows)):]
	shown := rows
	if pg.limit > 0 && len(shown) > pg.limit {
		shown = shown[:pg.limit]
	}
	shown = fit(shown, pg.budget)
	var note []string
	if len(shown) < len(rows) {
		note = append(note, fmt.Sprintf("limit: %d", len(shown)))
	}
	if pg.offset > 0 {
		note = append(note, fmt.Sprintf("offset: %d", pg.offset))
	}
	return shown, strings.Join(note, ", ")
}

func grepContent(files []fsx.GrepFile, at fsx.Spot, breaks, numbers bool, pg paging) string {
	var rows []string
	for i, f := range files {
		p := at.Show(f.Path)
		for j, l := range f.Lines {
			if breaks && (j == 0 && i > 0 || j > 0 && l.Line > f.Lines[j-1].Line+1) {
				rows = append(rows, "--")
			}
			sep := "-"
			if l.Match {
				sep = ":"
			}
			if numbers {
				rows = append(rows, fmt.Sprintf("%s%s%d%s%s", p, sep, l.Line, sep, l.Text))
			} else {
				rows = append(rows, p+sep+l.Text)
			}
		}
	}
	shown, note := pg.page(rows)
	out := strings.Join(shown, "\n")
	if out == "" {
		out = "No matches found"
		if pg.offset > 0 && len(rows) > 0 {
			out = "No entries at this offset"
		}
	}
	if note != "" {
		out += "\n[Showing results with pagination = " + note + "]"
	}
	return out
}

func grepCount(files []fsx.GrepFile, at fsx.Spot, pg paging) string {
	files = slices.SortedFunc(slices.Values(files), func(a, b fsx.GrepFile) int { return strings.Compare(a.Path, b.Path) })
	total := 0
	rows := make([]string, len(files))
	for i, f := range files {
		total += f.Matches
		rows[i] = fmt.Sprintf("%s:%d", at.Show(f.Path), f.Matches)
	}
	shown, note := pg.page(rows)
	out := strings.Join(shown, "\n")
	if out == "" {
		out = "No matches found"
		if total > 0 {
			out = "No entries at this offset"
		}
	}
	out += fmt.Sprintf("\nFound %d total %s across %d %s.", total, plural(total, "occurrence"), len(files), plural(len(files), "file"))
	if note != "" {
		out += " with pagination = " + note
	}
	return out
}

func grepPaths(files []fsx.GrepFile, at fsx.Spot, pg paging) string {
	files = slices.SortedFunc(slices.Values(files), func(a, b fsx.GrepFile) int {
		return cmp.Or(b.ModTime.Compare(a.ModTime), strings.Compare(a.Path, b.Path))
	})
	rows := make([]string, len(files))
	for i, f := range files {
		rows[i] = at.Show(f.Path)
	}
	shown, note := pg.page(rows)
	if len(shown) == 0 {
		if pg.offset > 0 && len(files) > 0 {
			return "No entries at this offset. [Showing results with pagination = " + note + "]"
		}
		return "No files found"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Found %d %s", len(shown), plural(len(shown), "file"))
	if note != "" {
		b.WriteString(" " + note)
	}
	for _, p := range shown {
		b.WriteString("\n" + p)
	}
	return b.String()
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
