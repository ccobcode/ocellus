package harness

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/changes"
)

// 经 store.Observe 注册的提交后广播: 除消息外各帧均为提交后现读快照, 持单会话发布锁 (pubLocks) 保证读与发有序且跨会话并发;
// session 帧同步广播至工作空间流.

var aspectNames = []struct {
	a    store.Aspect
	name string
}{
	{store.AspectRow, "row"}, {store.AspectRound, "round"}, {store.AspectQueue, "queue"}, {store.AspectQuestions, "questions"},
	{store.AspectShells, "shells"}, {store.AspectSchedules, "schedules"}, {store.AspectSteps, "steps"},
}

func (h *Harness) reportChanges(c store.Commit) {
	if h.changes == nil {
		return
	}
	for id, a := range c.Changed {
		f := changes.Fact{Topic: changes.TopicSession, ID: id}
		for _, n := range aspectNames {
			if a&n.a != 0 {
				f.What = append(f.What, n.name)
			}
		}
		h.changes.Publish(f)
	}
	for id := range c.Deleted {
		h.changes.Publish(changes.Fact{Topic: changes.TopicSession, ID: id, What: []string{"row"}})
	}
	for _, f := range c.Facts {
		h.changes.Publish(f)
	}
}

// publishCommit 按会话 id 依次广播消息 (按 seq) 与变更快照 (session 帧最后), 并上报变更流.
func (h *Harness) publishCommit(c store.Commit) {
	h.reportChanges(c)
	msgs := map[int64][]*session.Message{}
	for _, m := range c.Messages {
		msgs[m.SessionID] = append(msgs[m.SessionID], m)
	}
	ids := slices.Collect(maps.Keys(msgs))
	for id := range c.Changed {
		if _, ok := msgs[id]; !ok {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	for _, id := range ids {
		h.publishSession(c, id, msgs[id])
	}
}

func (h *Harness) publishSession(c store.Commit, id int64, msgs []*session.Message) {
	unlock, _ := h.pubLocks.lock(background(), id)
	defer unlock()
	slices.SortStableFunc(msgs, func(a, b *session.Message) int { return a.Seq - b.Seq })
	for _, m := range msgs {
		h.feed.publish(id, Feedback{Kind: "message", SessionID: id, Message: m})
	}
	a, changed := c.Changed[id]
	if !changed {
		return
	}
	if !h.feed.watched(id) {
		a &= store.AspectRow // 无会话订阅者时仅保留需广播至工作空间的 session 帧
		if !h.spaces.any() {
			return
		}
	}
	for _, fb := range h.frames(background(), id, a, -1) {
		h.feed.publish(id, fb)
		if fb.Kind == "session" {
			ws, gone := c.Deleted[id]
			if fb.Session != nil {
				ws = fb.Session.WorkspaceID
			} else if !gone {
				continue
			}
			h.spaces.publish(ws, fb)
		}
	}
}

// frames 读取指定方面的当前快照 (session 帧置于末尾), 读取失败仅记日志跳过.
// after < 0 时轮次仅取最近一轮, 否则取 seq <= after 所在轮及后续轮.
func (h *Harness) frames(ctx context.Context, id int64, a store.Aspect, after int) []Feedback {
	var out []Feedback
	read := func(what string, err error) bool {
		if err != nil {
			slog.Warn("read a session snapshot to publish", "session", id, "what", what, "err", err)
		}
		return err == nil
	}
	if a&store.AspectQueue != 0 {
		if q, err := h.st.QueuedInputs(ctx, id); read("queue", err) {
			out = append(out, Feedback{Kind: "queue", SessionID: id, Queue: q})
		}
	}
	if a&store.AspectQuestions != 0 {
		if q, err := h.st.SessionQuestions(ctx, id, question.StatusOpen); read("questions", err) {
			out = append(out, Feedback{Kind: "question", SessionID: id, Questions: q})
		}
	}
	if a&store.AspectShells != 0 {
		if sh, err := h.st.SessionShells(ctx, id); read("shells", err) {
			out = append(out, Feedback{Kind: "shell", SessionID: id, Shells: sh})
		}
	}
	if a&store.AspectSchedules != 0 {
		if sc, err := h.st.Schedules(ctx, id); read("schedules", err) {
			out = append(out, Feedback{Kind: "schedule", SessionID: id, Schedules: sc})
		}
	}
	if a&store.AspectSteps != 0 {
		// 空列表仍须下发以清空控制台步骤清单
		if steps, err := h.st.Steps(ctx, id); read("steps", err) {
			out = append(out, Feedback{Kind: "steps", SessionID: id, Steps: steps})
		}
	}
	if a&store.AspectRound != 0 {
		var rounds []session.Round
		var err error
		if after < 0 {
			rounds, err = h.st.LatestRound(ctx, id)
		} else {
			rounds, err = h.st.RoundsSince(ctx, id, after)
		}
		if read("rounds", err) && len(rounds) > 0 {
			out = append(out, Feedback{Kind: "round", SessionID: id, Rounds: rounds})
		}
	}
	if a&store.AspectRow != 0 {
		s, err := h.st.Session(ctx, id)
		switch {
		case errors.Is(err, store.ErrNotFound):
			out = append(out, Feedback{Kind: "session", SessionID: id})
		case read("session", err):
			out = append(out, Feedback{Kind: "session", SessionID: id, Session: s})
		}
	}
	return out
}
