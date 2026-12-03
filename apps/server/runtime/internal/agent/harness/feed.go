package harness

import (
	"context"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// Feedback 为会话实时反馈帧; 状态快照帧 (session, queue, question, round, shell, schedule, steps) 在提交后现读并整份替换 (见 publishCommit).
type Feedback struct {
	Kind      string           `json:"kind"` // message | session | queue | question | round | shell | schedule | steps | delta | output | retry | hook_blocked | read_only | compaction_failed
	SessionID int64            `json:"session_id"`
	Message   *session.Message `json:"message,omitempty"`
	// Session 在 session 帧中为空表示会话已彻底删除.
	Session   *session.Session    `json:"session,omitempty"`
	Queue     []*session.Input    `json:"queue,omitempty"`
	Questions []*question.Request `json:"questions,omitempty"`
	// Rounds 在提交后为最近一轮, 订阅快照为游标所在轮及后续轮 (见 store.RoundsSince).
	Rounds    []session.Round  `json:"rounds,omitempty"`
	Shells    []*session.Shell `json:"shells,omitempty"`
	Schedules []store.Schedule `json:"schedules,omitempty"`
	// Retry 为瞬态重试状态 (不落库).
	Retry *CallRetry `json:"retry,omitempty"`
	// Delta 为瞬态流式增量 (不落库): Thinking 标示思考文本, Tool 非空时为部分工具参数 JSON.
	Delta    string `json:"delta,omitempty"`
	Thinking bool   `json:"thinking,omitempty"`
	Tool     string `json:"tool,omitempty"`
	// Output 为前台工具瞬态输出尾部全量快照 (不落库).
	Output    string          `json:"output,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Steps     []*session.Step `json:"steps,omitempty"`
	// Key 与 Args 为瞬态提示帧 (hook_blocked, read_only, compaction_failed) 的双语词表键与参数.
	Key  string            `json:"key,omitempty"`
	Args map[string]string `json:"args,omitempty"`
}

func hookBlocked(sessionID int64, reason string) Feedback {
	if reason == "" {
		return Feedback{Kind: "hook_blocked", SessionID: sessionID, Key: "feed.hookBlocked"}
	}
	return Feedback{Kind: "hook_blocked", SessionID: sessionID, Key: "feed.hookBlockedBecause", Args: map[string]string{"reason": reason}}
}

func readOnlyRefused(s *session.Session, code string) Feedback {
	return Feedback{Kind: "read_only", SessionID: s.ID, Key: "composer.readOnly." + code, Args: map[string]string{"role": s.Role}}
}

func compactionFailed(sessionID int64, err error) Feedback {
	return Feedback{Kind: "compaction_failed", SessionID: sessionID, Key: "feed.compactionFailed", Args: map[string]string{"error": err.Error()}}
}

// CallRetry 描述模型调用退避重试状态 (Attempt 从 1 计数).
type CallRetry struct {
	Attempt int       `json:"attempt"`
	Max     int       `json:"max"`
	At      time.Time `json:"at"`
	Error   string    `json:"error"`
}

// feed 按键 (会话或工作空间 id) 扇出反馈; 慢消费者缓冲满时直接断开, 由订阅方凭 seq 重连续传.
type feed struct {
	mu   sync.Mutex
	subs map[int64]map[chan Feedback]struct{}
}

func newFeed() *feed { return &feed{subs: map[int64]map[chan Feedback]struct{}{}} }

func (f *feed) add(id int64, first ...Feedback) chan Feedback {
	ch := make(chan Feedback, 512+len(first))
	for _, fb := range first {
		ch <- fb
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.subs[id] == nil {
		f.subs[id] = map[chan Feedback]struct{}{}
	}
	f.subs[id][ch] = struct{}{}
	return ch
}

func (f *feed) remove(id int64, ch chan Feedback) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.subs[id][ch]; ok {
		delete(f.subs[id], ch)
		close(ch)
		if len(f.subs[id]) == 0 {
			delete(f.subs, id)
		}
	}
}

func (f *feed) publish(key int64, fb Feedback) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for ch := range f.subs[key] {
		select {
		case ch <- fb:
		default:
			delete(f.subs[key], ch)
			close(ch)
		}
	}
}

func (f *feed) watched(key int64) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs[key]) > 0
}

func (f *feed) any() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.subs) > 0
}

// say 向会话订阅者直接推送实时反馈 (流式增量, 前台输出, 重试, 步骤更新与瞬态提示).
func (h *Harness) say(fb Feedback) { h.feed.publish(fb.SessionID, fb) }

// Subscribe 订阅会话反馈流: 先补发 seq > after 的历史消息与全量状态快照, 再持续推送提交帧与实时反馈; 通道关闭表示 ctx 取消或消费滞后断开.
func (h *Harness) Subscribe(ctx context.Context, id int64, after int) (<-chan Feedback, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	// 持会话发布锁先读快照并注册订阅, 保证快照早于后续提交帧; 与历史查询间的重叠消息按 seq 去重.
	unlock, err := h.pubLocks.lock(ctx, id)
	if err != nil {
		return nil, err
	}
	snapshot := h.frames(ctx, id, store.AspectRow|store.AspectRound|store.AspectQueue|store.AspectQuestions|store.AspectShells|store.AspectSchedules|store.AspectSteps, max(after, 0))
	sub := h.feed.add(id, snapshot...)
	unlock()
	out := make(chan Feedback, 64)
	go func() {
		defer Guard("subscribe")
		defer close(out)
		defer h.feed.remove(id, sub)
		last := after
		for {
			msgs, err := h.st.Messages(background(), id, last, 200)
			if err != nil {
				return
			}
			for i := range msgs {
				select {
				case out <- Feedback{Kind: "message", SessionID: id, Message: &msgs[i]}:
				case <-ctx.Done():
					return
				}
				last = msgs[i].Seq
			}
			if len(msgs) < 200 {
				break
			}
		}
		for {
			select {
			case fb, ok := <-sub:
				if !ok {
					return
				}
				if fb.Kind == "message" {
					// 跳过已发消息; 末条消息可能被原地追加补齐结果, 相同 seq 仍下发由订阅方覆盖.
					if fb.Message.Seq < last {
						continue
					}
					last = fb.Message.Seq
				}
				select {
				case out <- fb:
				case <-ctx.Done():
					return
				}
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// SubscribeWorkspace 订阅工作空间内会话行变更快照 (不含初始存量列表); 通道关闭表示 ctx 取消或消费滞后断开.
func (h *Harness) SubscribeWorkspace(ctx context.Context, workspaceID int64) (<-chan Feedback, error) {
	sub := h.spaces.add(workspaceID)
	context.AfterFunc(ctx, func() { h.spaces.remove(workspaceID, sub) })
	return sub, nil
}
