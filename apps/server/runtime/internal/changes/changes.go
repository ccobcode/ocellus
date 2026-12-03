// Package changes 聚合各领域上报的变更事实并经 SSE 推送给控制台 (见 @docs/runtime/changes.md).
package changes

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	TopicSession    = "session"
	TopicAutomators = "automators"
	TopicWorkspaces = "workspaces"
	TopicFiles      = "files"
	TopicPlugin     = "plugin"
	TopicMCP        = "mcp"
)

// Fact 表示单个对象的变更事实; What 为空表示对象整体变更, 同对象合并时 What 取并集.
type Fact struct {
	Topic     string   `json:"topic"`
	ID        int64    `json:"id,omitempty"`
	Workspace int64    `json:"workspace,omitempty"`
	Plugin    string   `json:"plugin,omitempty"`
	What      []string `json:"what,omitempty"`
}

// Frame 为推送给订阅者的单帧; Reset 为真表示可能存在遗漏, 订阅者需全量重取.
type Frame struct {
	Reset bool   `json:"reset,omitempty"`
	Facts []Fact `json:"facts,omitempty"`
}

// Window 为变更合并窗口.
const Window = 200 * time.Millisecond

// everything 在合并表中标记整对象变更 (无具体 What).
const everything = ""

type object struct {
	topic, plugin string
	id, workspace int64
}

type subscriber struct {
	ch   chan Frame
	lost bool
}

// Hub 聚合变更事实并向订阅者广播; nil Hub 的 Publish 为空操作.
type Hub struct {
	mu      sync.Mutex
	pending map[object]map[string]bool
	order   []object
	subs    map[*subscriber]struct{}
	timer   *time.Timer
	closed  bool
}

func New() *Hub {
	return &Hub{pending: map[object]map[string]bool{}, subs: map[*subscriber]struct{}{}}
}

// Publish 非阻塞地记录变更事实, 合并窗口到期后由计时器统一发出.
func (h *Hub) Publish(f Fact) {
	if h == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.subs) == 0 {
		return
	}
	o := object{topic: f.Topic, plugin: f.Plugin, id: f.ID, workspace: f.Workspace}
	what, ok := h.pending[o]
	if !ok {
		what = map[string]bool{}
		h.pending[o] = what
		h.order = append(h.order, o)
	}
	if len(f.What) == 0 {
		what[everything] = true
	}
	for _, w := range f.What {
		what[w] = true
	}
	if h.timer == nil {
		h.timer = time.AfterFunc(Window, h.flush)
	}
}

func (h *Hub) flush() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.timer = nil
	facts := make([]Fact, 0, len(h.order))
	for _, o := range h.order {
		f := Fact{Topic: o.topic, ID: o.id, Workspace: o.workspace, Plugin: o.plugin}
		if what := h.pending[o]; !what[everything] {
			for w := range what {
				f.What = append(f.What, w)
			}
			slices.Sort(f.What)
		}
		facts = append(facts, f)
	}
	h.pending, h.order = map[object]map[string]bool{}, nil
	lagging := false
	for s := range h.subs {
		frame := Frame{Facts: facts}
		switch {
		case s.lost:
			frame = Frame{Reset: true}
		case len(facts) == 0:
			continue
		}
		select {
		case s.ch <- frame:
			s.lost = false
		default:
			s.lost, lagging = true, true
		}
	}
	// 存在积压订阅者时继续调度下一窗口, 待其消费后补发 reset.
	if lagging {
		h.timer = time.AfterFunc(Window, h.flush)
	}
}

// Subscribe 订阅变更流, 首帧固定为 reset; 返回通道与退订函数.
func (h *Hub) Subscribe() (<-chan Frame, func()) {
	s := &subscriber{ch: make(chan Frame, 32)}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		close(s.ch)
		return s.ch, func() {}
	}
	s.ch <- Frame{Reset: true}
	h.subs[s] = struct{}{}
	h.mu.Unlock()
	return s.ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if _, ok := h.subs[s]; ok {
			delete(h.subs, s)
			close(s.ch)
		}
	}
}

// Close 关闭全部订阅以解除长连接阻塞, 后续订阅立即结束.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.closed = true
	for s := range h.subs {
		delete(h.subs, s)
		close(s.ch)
	}
}

// ServeHTTP 以 SSE 输出变更流 (GET /api/v1/changes).
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	frames, stop := h.Subscribe()
	defer stop()
	httpx.SSE(w, r, frames, nil, func(w io.Writer, f Frame) {
		data, _ := json.Marshal(f)
		fmt.Fprintf(w, "event: change\ndata: %s\n\n", data)
	})
}
