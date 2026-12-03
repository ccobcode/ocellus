package fstools

import (
	"bytes"

	"znkr.io/diff"
	"znkr.io/diff/textdiff"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// change 为文件修改工具的 Display 载荷 (供控制台渲染 diff, 不发给模型).
type change struct {
	Path    string `json:"path"`
	Created bool   `json:"created,omitempty"`
	Added   int    `json:"added"`
	Removed int    `json:"removed"`
	Hunks   []hunk `json:"hunks,omitempty"`
	// Clipped 为 true 表示 Hunks 因超出限制截断; Added 与 Removed 始终为全量计数.
	Clipped bool `json:"clipped,omitempty"`
}

// hunk 行号从 1 起; Lines 每行以 ' ', '-', '+' 开头, 去尾 \n 并保留行内 \r 以区分 CRLF/LF.
type hunk struct {
	OldStart int      `json:"old_start"`
	OldLines int      `json:"old_lines"`
	NewStart int      `json:"new_start"`
	NewLines int      `json:"new_lines"`
	Lines    []string `json:"lines"`
}

const (
	contextLines = 3
	maxDiffLines = 2000
	maxDiffBytes = 256 << 10
	maxDiffLine  = fsx.MaxLine
)

// diffOf 计算 old 到 next 的行级 diff (新建文件仅统计行数, 二进制仅记路径); 超出上限时截断 Hunks 并置 Clipped.
func diffOf(path string, old, next []byte, created bool) *change {
	c := &change{Path: path, Created: created}
	if created {
		c.Added = lineCount(next)
		return c
	}
	if fsx.IsBinary(old) || fsx.IsBinary(next) {
		return c
	}
	lines, size := 0, 0
	for _, dh := range textdiff.Hunks(old, next, diff.Context(contextLines), textdiff.IndentHeuristic()) {
		h := hunk{OldStart: dh.LineNoX + 1, NewStart: dh.LineNoY + 1}
		for _, e := range dh.Edits {
			sign := " "
			switch e.Op {
			case diff.Delete:
				c.Removed++
				sign = "-"
			case diff.Insert:
				c.Added++
				sign = "+"
			}
			if c.Clipped {
				continue
			}
			line := sign + shown(e.Line)
			if lines == maxDiffLines || size+len(line) > maxDiffBytes {
				c.Clipped = true
				continue
			}
			if e.Op != diff.Insert {
				h.OldLines++
			}
			if e.Op != diff.Delete {
				h.NewLines++
			}
			h.Lines = append(h.Lines, line)
			lines, size = lines+1, size+len(line)
		}
		if len(h.Lines) > 0 {
			c.Hunks = append(c.Hunks, h)
		}
	}
	return c
}

func lineCount(b []byte) int {
	n := bytes.Count(b, []byte{'\n'})
	if len(b) > 0 && b[len(b)-1] != '\n' {
		n++
	}
	return n
}

func shown(line []byte) string {
	return clip.Runes(string(bytes.TrimSuffix(line, []byte{'\n'})), maxDiffLine)
}
