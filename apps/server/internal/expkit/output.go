package expkit

import (
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	outputHeadLimit  = 1 << 20
	outputTailLimit  = 1 << 18
	outputTotalLimit = 4 << 20
	outputFrameBytes = 4096 // 单次流式推送的尾部窗口
)

// boundedOutput 按头尾窗口收集流式输出, 并按 UTF-8 边界截取尾部快照.
type boundedOutput struct {
	mu        sync.Mutex
	head      []byte
	tail      []byte
	total     int64
	truncated bool
}

func (o *boundedOutput) Write(p []byte) {
	if len(p) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.total += int64(len(p))
	if o.total > outputTotalLimit {
		o.truncated = true
		// 超限后仅刷新尾部窗口, 头部保持固定.
		o.appendTail(p)
		return
	}
	if room := outputHeadLimit - len(o.head); room > 0 {
		n := min(room, len(p))
		o.head = append(o.head, p[:n]...)
		if n < len(p) {
			o.truncated = true
		}
	} else {
		o.truncated = true
	}
	o.appendTail(p)
}

func (o *boundedOutput) appendTail(p []byte) {
	if len(p) >= outputTailLimit {
		o.tail = append(o.tail[:0], p[len(p)-outputTailLimit:]...)
		return
	}
	o.tail = append(o.tail, p...)
	if len(o.tail) > 2*outputTailLimit {
		o.tail = append(o.tail[:0], o.tail[len(o.tail)-outputTailLimit:]...)
	}
}

func (o *boundedOutput) Latest(n int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.tail) == 0 {
		return ""
	}
	b := o.tail[max(0, len(o.tail)-n):]
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

func (o *boundedOutput) Text() (string, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.truncated && o.total <= int64(len(o.head)) {
		return strings.ToValidUTF8(string(o.head), "\uFFFD"), false
	}
	tailStart := max(0, len(o.tail)-outputTailLimit)
	tail := o.tail[tailStart:]
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	combined := string(o.head) + "\n... (output truncated; middle omitted)\n" + string(tail)
	return strings.ToValidUTF8(combined, "\uFFFD"), true
}
