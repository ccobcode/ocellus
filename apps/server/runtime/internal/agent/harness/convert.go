package harness

import (
	"encoding/json"
	"fmt"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

func toLoopMessages(in []session.Message) []loop.Message {
	out := make([]loop.Message, 0, len(in))
	for _, m := range in {
		if !forModel(m.Kind) {
			continue
		}
		lm := loop.Message{Role: m.Role, Kind: m.Kind}
		_ = json.Unmarshal(m.Parts, &lm.Parts)
		if m.Role == "assistant" && len(m.Meta) > 0 { // 仅 assistant 消息的 meta 为 loop.MessageMeta
			var meta loop.MessageMeta
			if json.Unmarshal(m.Meta, &meta) == nil {
				lm.Meta = &meta
			}
		}
		out = append(out, lm)
	}
	return out
}

// Harness 写入的消息种类 (运行时合成消息为 loop.KindSynthetic, 模型回复为空).
const (
	kindInput = "input"
	// kindError 仅记录于历史展示, 不发送给模型.
	kindError = "error"
	// kindRetry 为重放失败轮次的历史标记, 不发送给模型.
	kindRetry = "retry"
)

func forModel(kind string) bool { return kind != kindError && kind != kindRetry }

func (h *Harness) appendMessageOut(st *store.Tx, sessionID int64, seq int, m loop.Message) (*session.Message, error) {
	var meta json.RawMessage
	if m.Meta != nil {
		meta, _ = json.Marshal(m.Meta)
	}
	return h.appendMessageMeta(st, sessionID, seq, m, meta)
}

// appendInput 落库输入消息并在 meta 中记录 input 种类 (InputExternal 另记 sender), 供控制台与人工输入识别使用, 不发送给模型.
func (h *Harness) appendInput(st *store.Tx, sessionID int64, seq int, t taken) (*session.Message, error) {
	m := inputMeta{Input: t.in.Kind}
	if t.in.Kind == session.InputExternal {
		m.Sender = t.in.Sender
	}
	meta, _ := json.Marshal(m)
	return h.appendMessageMeta(st, sessionID, seq, *t.msg, meta)
}

type inputMeta struct {
	Input  string `json:"input"`
	Sender string `json:"sender,omitempty"`
}

// appendMessageMeta 落库消息并同事务写入工具完成事件; 非输入类合成消息 (KindSynthetic 且无 meta) 的每个片段必须携带 Origin.
func (h *Harness) appendMessageMeta(st *store.Tx, sessionID int64, seq int, m loop.Message, meta json.RawMessage) (*session.Message, error) {
	if m.Kind == loop.KindSynthetic && meta == nil {
		for _, p := range m.Parts {
			if p.Origin == nil {
				return nil, fmt.Errorf("runtime-inserted message %d of session %d has a part without a source", seq, sessionID)
			}
		}
	}
	parts, err := json.Marshal(m.Parts)
	if err != nil {
		return nil, err
	}
	sm := &session.Message{SessionID: sessionID, Seq: seq, Role: m.Role, Kind: m.Kind, Parts: parts, Meta: meta}
	if err := st.AppendMessage(background(), sm); err != nil {
		return nil, err
	}
	if err := h.appendToolCompletions(st, sessionID, seq, m); err != nil {
		return nil, err
	}
	return sm, nil
}

// persistMessage 在事务内校验执行单元归属 (hold) 后落库消息.
func (u *unit) persistMessage(seq int, m loop.Message) error {
	return u.h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "message"); err != nil {
			return err
		}
		_, err := u.h.appendMessageOut(tx, u.id, seq, m)
		return err
	})
}

// persistCompaction 在单事务内校验归属, 落库压缩摘要并写入 PreCompact 与 PostCompact 生命周期事件.
func (u *unit) persistCompaction(s *session.Session, seq int, m loop.Message, trigger, instructions string) error {
	h := u.h
	return h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "compaction"); err != nil {
			return err
		}
		if _, err := h.appendMessageOut(tx, s.ID, seq, m); err != nil {
			return err
		}
		pre, post := h.hookInput(s, hook.PreCompact), h.hookInput(s, hook.PostCompact)
		pre.Trigger, pre.CustomInstructions = trigger, instructions
		post.Trigger = trigger
		for _, p := range m.Parts {
			post.CompactSummary += p.Summary
		}
		for _, in := range []hook.Input{pre, post} {
			if err := h.appendLifecycle(background(), tx.Store, in); err != nil {
				return err
			}
		}
		return nil
	})
}

// persistMessageClearBatch 在单事务内落库续跑首条工具结果消息并清除挂起批次, 防止崩溃重启后重复重放.
func (u *unit) persistMessageClearBatch(seq int, m loop.Message) error {
	return u.h.st.InTx(background(), func(tx *store.Tx) error {
		if _, err := u.hold(tx, "message"); err != nil {
			return err
		}
		if _, err := u.h.appendMessageOut(tx, u.id, seq, m); err != nil {
			return err
		}
		return tx.ClearBatch(background(), u.id)
	})
}

// danglingResults 以中断结果 (loop.Unfinished) 补齐历史末尾未配对的工具调用: 末尾为 assistant 时追加结果消息, 末尾为不完整 tool_result 时原地合并.
// 仅返回待落库的调用记录 (消息由 publishCommit 随提交广播), 由调用方在事务提交后写入, 避免事务内另开连接导致写锁死锁.
func (h *Harness) danglingResults(tx *store.Tx, s *session.Session, why string) (written, error) {
	sessionID := s.ID
	result := loop.ToolResult{Output: loop.Unfinished(why), IsError: true, Interrupted: true}
	last, err := tx.LastMessage(background(), sessionID)
	if err != nil {
		if err == store.ErrNotFound {
			return written{}, nil
		}
		return written{}, err
	}
	callsOf := func(m *session.Message) []loop.Part {
		var parts, calls []loop.Part
		_ = json.Unmarshal(m.Parts, &parts)
		for _, p := range parts {
			if p.Type == "tool_call" {
				calls = append(calls, p)
			}
		}
		return calls
	}
	var records []loop.CallRecord
	interrupted := func(calls []loop.Part, answered map[string]bool) []loop.Part {
		var out []loop.Part
		for _, c := range calls {
			if !answered[c.ToolUseID] {
				out = append(out, loop.ResultPart(c.ToolUseID, result))
				records = append(records, loop.CallRecord{
					Call: loop.ToolCall{ID: c.ToolUseID, Name: c.Name, Input: c.Input}, Outcome: loop.CallInterrupted, Result: result,
				})
			}
		}
		return out
	}
	switch last.Role {
	case "assistant":
		missing := interrupted(callsOf(last), nil)
		if len(missing) == 0 {
			return written{}, nil
		}
		seq, err := tx.NextSeq(background(), sessionID)
		if err != nil {
			return written{}, err
		}
		_, err = h.appendMessageOut(tx, sessionID, seq, loop.Message{Role: "user", Parts: missing})
		return written{calls: records}, err
	case "user":
		if last.Seq == 0 {
			return written{}, nil
		}
		prev, err := tx.MessageAt(background(), sessionID, last.Seq-1)
		if err != nil || prev.Role != "assistant" {
			return written{}, nil
		}
		var parts []loop.Part
		_ = json.Unmarshal(last.Parts, &parts)
		answered := map[string]bool{}
		for _, p := range parts {
			if p.Type == "tool_result" {
				answered[p.ToolUseID] = true
			}
		}
		if len(answered) == 0 {
			return written{}, nil
		}
		missing := interrupted(callsOf(prev), answered)
		if len(missing) == 0 {
			return written{}, nil
		}
		raw, _ := json.Marshal(missing)
		_, err = tx.AppendParts(background(), sessionID, last.Seq, raw)
		return written{calls: records}, err
	}
	return written{}, nil
}

const (
	whyRestart        = "a restart interrupted it"
	whyRestartTimeout = "the round timed out while the process restarted"
	whyRoundEnded     = "the round had already ended"
	whyRestartStop    = "the round was stopped while the process restarted"
)
