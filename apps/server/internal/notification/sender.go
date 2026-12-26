package notification

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode/utf16"
)

// Message 为渠道无关的一条消息，标题（首行为页眉，见 headed）与正文均为纯文本，排版由 sender 决定。
type Message struct {
	Title, Body string
}

// sender 为一种通知服务的接入。
type sender interface {
	// check 校验接收配置与凭据，返回只含已知键的接收配置。
	check(settings map[string]string, secret string) (map[string]string, error)
	// limit 为单条消息标题与正文合计的 UTF-16 长度上限。
	limit() int
	// send 发送一条消息；失败时返回 *sendError，其文本不得含凭据。
	send(ctx context.Context, settings map[string]string, secret string, m Message) error
}

// sendError 为发送失败：permanent 表示重试无用，retryAfter 大于 0 表示服务限流、到时再发。
type sendError struct {
	msg        string
	permanent  bool
	retryAfter time.Duration
}

func (e *sendError) Error() string { return e.msg }

func textLen(s string) int { return len(utf16.Encode([]rune(s))) }

// partMark 为多段消息标题后序号的预留长度。
const partMark = 16

// split 把正文按行切成标题与正文合计不超过 limit 的若干条，多于一条时标题带序号；单行超限时截断。
func split(m Message, limit int) []Message {
	if textLen(m.Title)+textLen(m.Body) <= limit {
		return []Message{m}
	}
	m.Title = clip(m.Title, limit/4)
	room := limit - textLen(m.Title) - partMark
	var bodies []string
	var part strings.Builder
	used := 0
	flush := func() {
		if body := strings.TrimSpace(part.String()); body != "" {
			bodies = append(bodies, body)
		}
		part.Reset()
		used = 0
	}
	for line := range strings.SplitSeq(m.Body, "\n") {
		line = clip(line, (room-1)/2)
		n := textLen(line) + 1
		if used+n > room {
			flush()
		}
		part.WriteString(line + "\n")
		used += n
	}
	flush()
	out := make([]Message, len(bodies))
	for i, body := range bodies {
		out[i] = Message{Title: m.Title, Body: body}
		if len(bodies) > 1 {
			out[i].Title = fmt.Sprintf("%s (%d/%d)", m.Title, i+1, len(bodies))
		}
	}
	return out
}

// clip 把文本截到至多 n 个字符，截断处以省略号结尾。
func clip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:max(n-1, 0)])) + "…"
}
