package loop

import (
	"fmt"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// Unfinished 生成工具未完成时的说明文案.
func Unfinished(why string) string {
	return "Interrupted: this call did not finish (" + why + "); it is unknown how far it got. Check before running it again if needed."
}

func ResultPart(id string, r ToolResult) Part {
	return Part{Type: "tool_result", ToolUseID: id, Output: r.Output, IsError: r.IsError, Media: r.Media, Display: r.Display, Origin: r.Origin, Seen: r.Seen}
}

// clipOutput 按字符上限 n 截断工具输出并附截断提示 (n <= 0 不截断).
func clipOutput(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	note := fmt.Sprintf("\n\n(Output truncated at the %d-character limit for a tool result. If the tool can filter or page its output, call it again for a smaller part.)", n)
	return clip.Runes(s, max(1, n-utf8.RuneCountInString(note))) + note
}

func cloneMessages(in []Message) []Message {
	out := make([]Message, len(in))
	for i, m := range in {
		parts := make([]Part, len(m.Parts))
		copy(parts, m.Parts)
		m.Parts = parts
		out[i] = m
	}
	return out
}
