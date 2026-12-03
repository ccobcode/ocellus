package harness

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 输入预处理与轮中取走: 经 UserPromptSubmit 并通过 RoundInput 挂载各领域片段 (输入正文置末), 事件类领域经 PreModelCall 排在输入前.

// taken 表示单条已预处理输入: 被阻止时 msg 为 nil (原因记于 blocked), InputContinue 为无消息触发项 (trigger=true).
type taken struct {
	in      *session.Input
	msg     *loop.Message
	blocked string
	trigger bool
}

// prepareInputs 将待处理输入转为本轮消息并更新 ledger, 返回可触发执行条数.
// 模型指令 (system/developer) 与触发类 (InputReplay/InputContinue) 跳过 UserPromptSubmit; 其余输入经 prompt 触发 hook 并挂载 RoundInput 上下文.
func (u *unit) prepareInputs(s *session.Session, r *role.Role, ins []*session.Input, ledger map[string]json.RawMessage) ([]taken, int) {
	batch := make([]taken, 0, len(ins))
	runnable := 0
	for _, in := range ins {
		text := []loop.Part{{Type: "text", Text: in.Text}}
		switch {
		case instruction(in.Role):
			batch = append(batch, taken{in: in, msg: &loop.Message{Role: in.Role, Kind: kindInput, Parts: text}})
			runnable++
			continue
		case in.Kind == session.InputContinue:
			batch = append(batch, taken{in: in, trigger: true})
			runnable++
			continue
		case in.Kind == session.InputReplay:
			// 仅落库重放标记, 不发给模型
			batch = append(batch, taken{in: in, msg: &loop.Message{Role: "user", Kind: kindRetry, Parts: text}})
			runnable++
			continue
		}
		t := u.prompt(s, r, in, ledger)
		batch = append(batch, t)
		if t.msg != nil {
			runnable++
		}
	}
	return batch, runnable
}

// prompt 执行 UserPromptSubmit 并组装 RoundInput 上下文. 决定持久化在 Input.PromptHook 上, 轮启动失败或重启后直接复用, 确保每条输入仅触发一次.
func (u *unit) prompt(s *session.Session, r *role.Role, in *session.Input, ledger map[string]json.RawMessage) taken {
	h := u.h
	ph := in.PromptHook
	if ph == nil {
		hi := h.hookInput(s, hook.UserPromptSubmit)
		hi.Prompt = in.Text
		out := h.fire(background(), hi)
		ph = &session.PromptHook{}
		switch sp := out.Specific; {
		case out.Blocked():
			ph.Blocked, ph.Reason = true, out.Reason
		case sp != nil:
			ph.Context = sp.AdditionalContext
		}
		if err := h.st.RecordPromptHook(background(), in.ID, *ph); err != nil {
			slog.Warn("record the UserPromptSubmit outcome on the input; it fires again if this round does not begin", "session", s.ID, "input", in.ID, "err", err)
		}
	}
	t := taken{in: in}
	if ph.Blocked {
		t.blocked = ph.Reason
		return t
	}
	o := &Occasion{Moment: RoundInput, Session: s, Role: r, Input: in, ledger: ledger, HookContext: ph.Context}
	parts := append(h.life.parts(background(), o), h.inputPart(s, r, in))
	msgKind := kindInput
	if in.Kind == session.InputParent || in.Kind == session.InputPeer {
		msgKind = loop.KindSynthetic
	}
	t.msg = &loop.Message{Role: "user", Kind: msgKind, Parts: parts}
	return t
}

// inputPart 格式化输入正文: 跨会话消息包装为 <cross-session-message>, Skill 调用转为命令标签 (正文由 skillContext 置前), 其余保留原文.
func (h *Harness) inputPart(s *session.Session, r *role.Role, in *session.Input) loop.Part {
	text := in.Text
	switch {
	case in.Kind == session.InputPeer:
		text = peerMessage(in.FromSessionID, in.Text)
	default:
		if sk, args, ok := invokedSkill(h.catalog, s, r, in); ok {
			text = commandTags(sk.Name, args)
		}
	}
	return loop.Part{Type: "text", Text: text}
}

// roundStartTimeout 限制轮首上下文采集耗时, 超时跳过以避免阻塞开轮.
const roundStartTimeout = 10 * time.Second

// roundContext 在取得执行名额后采集 ContextStart (首轮, 各领域独立合成消息) 或 RoundStart (后续轮, 置入首条 user 输入前);
// 纯 ledger 片段优先附着于首条任意非重放输入, 无可附着输入时独立输出合成消息.
func (u *unit) roundContext(s *session.Session, r *role.Role, batch []taken, first bool, start string, ledger map[string]json.RawMessage) []Contribution {
	h := u.h
	ctx, cancel := context.WithTimeout(background(), roundStartTimeout)
	defer cancel()
	var starts []Contribution
	var parts []loop.Part
	if first {
		for _, c := range h.life.contributions(ctx, &Occasion{Moment: ContextStart, Session: s, Role: r, HookContext: start, ledger: ledger}) {
			if len(c.Parts) == 1 && c.Parts[0].Type == "ledger" {
				parts = append(parts, c.Parts...)
			} else {
				starts = append(starts, c)
			}
		}
	} else {
		parts = h.life.parts(ctx, &Occasion{Moment: RoundStart, Session: s, Role: r, ledger: ledger})
	}
	if len(parts) == 0 {
		return starts
	}
	ledgerOnly := !slices.ContainsFunc(parts, func(p loop.Part) bool { return p.Type != "ledger" })
	for _, t := range batch {
		if t.msg == nil || t.msg.Kind == kindRetry || (t.msg.Role != "user" && !ledgerOnly) {
			continue
		}
		t.msg.Parts = append(parts, t.msg.Parts...)
		return starts
	}
	return append(starts, Contribution{Parts: parts})
}

// startContext 在首轮启动前触发 SessionStart (子会话为 SubagentStart) 并将附加文本落库复用, 保证单会话仅触发一次;
// 对应生命周期事件已在建会话事务内写入.
func (u *unit) startContext(s *session.Session) (string, error) {
	h := u.h
	if text, fired, err := h.st.StartHook(background(), s.ID); err != nil || fired {
		return text, err
	}
	in := h.hookInput(s, hook.SessionStart)
	in.Source = "startup"
	if s.ParentSessionID != nil {
		in = h.childHookInput(s, hook.SubagentStart)
	}
	var text string
	if sp := h.fire(background(), in).Specific; sp != nil {
		text = sp.AdditionalContext
	}
	if err := h.st.RecordStartHook(background(), s.ID, text); err != nil {
		slog.Warn("record the session start hook's context; it fires again if the first round does not begin", "session", s.ID, "err", err)
	}
	return text, nil
}

// takeInputs 供 loop 在每次调模型前原子取走未送达事件 (置前) 与轮中插队输入 (跳过 NextRound, InputReplay 与 InputContinue),
// 停止中或失去归属 (hold) 时放弃. fresh 为 true 表示首步跳过事件拉取 (已由 newRound 取走).
func (u *unit) takeInputs(s *session.Session, r *role.Role, fresh bool) func(seq int) []loop.Message {
	h := u.h
	return func(seq int) []loop.Message {
		ins, err := h.st.QueuedInputs(background(), s.ID)
		if err != nil {
			ins = nil
		}
		ins = slices.DeleteFunc(beforeCompact(ins), func(in *session.Input) bool {
			return in.NextRound || in.Kind == session.InputReplay || in.Kind == session.InputContinue
		})
		var ev pulled
		if fresh {
			fresh = false
		} else if ev, err = h.pullEvents(s, r); err != nil {
			slog.Warn("read undelivered events, left for the next step", "session", s.ID, "err", err)
			ev = pulled{}
		}
		if len(ins) == 0 && len(ev.evs) == 0 {
			return nil
		}
		var ledger map[string]json.RawMessage
		if len(ins) > 0 {
			hist, err := h.st.MessagesForRun(background(), s.ID)
			if err != nil {
				slog.Warn("read the history for inputs that arrived mid-round, left for the next step", "session", s.ID, "err", err)
				return nil
			}
			ledger = ledgerOf(hist)
		}
		batch, _ := u.prepareInputs(s, r, ins, ledger)
		var out []loop.Message
		var blocked []string
		err = h.st.InTx(background(), func(tx *store.Tx) error {
			out, blocked = nil, nil
			locked, err := u.hold(tx, "mid-round inputs")
			if err != nil || locked.Stopping() {
				return err
			}
			if len(ev.evs) > 0 {
				evMsgs, err := h.writeEvents(tx, s.ID, seq, ev)
				if err != nil {
					return err
				}
				out = evMsgs
			}
			for _, t := range batch {
				ok, err := tx.MarkInputProcessed(background(), t.in.ID)
				if err != nil {
					return err
				}
				switch {
				case !ok: // 已被并发作废或取走
				case t.msg == nil:
					blocked = append(blocked, t.blocked)
				default:
					if _, err := h.appendInput(tx, s.ID, seq+len(out), t); err != nil {
						return err
					}
					out = append(out, *t.msg)
				}
			}
			return nil
		})
		if err != nil {
			if !errors.Is(err, errCutOff) {
				slog.Warn("take events and inputs that arrived mid-round, left for the next step", "session", s.ID, "err", err)
			}
			return nil
		}
		for _, reason := range blocked {
			h.say(hookBlocked(s.ID, reason))
		}
		return out
	}
}
