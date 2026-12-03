package harness

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/ctxml"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 事件类领域 (EventDomain) 在 PreModelCall 经拉取投递: 先读取事件序号 (store.EventSeq) 再于事务外只读拉取未送达事项,
// 随后在单事务内执行 Ack, 写入历史并推进确认序号.

// errEventsUnread 表示部分事件类领域拉取失败, 跳过确认序号推进并由执行单元退避重试.
var errEventsUnread = errors.New("undelivered events were not all read this time")

// pulled 保存单次拉取结果: rung 为拉取前读取的事件序号; partial 为 true 时仅投递已读事项, 跳过确认序号推进.
type pulled struct {
	evs     []Contribution
	rung    int64
	partial bool
}

func (h *Harness) pullEvents(s *session.Session, r *role.Role) (pulled, error) {
	rung, err := h.st.EventSeq(background(), s.ID)
	if err != nil {
		return pulled{}, err
	}
	o := &Occasion{Moment: PreModelCall, Session: s, Role: r}
	evs := h.life.contributions(background(), o)
	return pulled{evs: evs, rung: rung, partial: o.partial}, nil
}

// writeEvents 在事务内按序 Ack 并写入事件消息, 全量拉取成功时将确认序号推进至 p.rung.
func (h *Harness) writeEvents(tx *store.Tx, sessionID int64, seq int, p pulled) ([]loop.Message, error) {
	var msgs []loop.Message
	for _, e := range p.evs {
		if e.Ack != nil {
			ok, err := e.Ack(background(), tx.Store)
			if err != nil {
				return nil, err
			}
			if !ok {
				continue
			}
		}
		if len(e.Parts) == 0 {
			continue // 仅推进游标, 跳过空消息写入
		}
		m := loop.Message{Role: "user", Kind: loop.KindSynthetic, Parts: e.Parts}
		if _, err := h.appendMessageMeta(tx, sessionID, seq+len(msgs), m, nil); err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	if p.partial {
		return msgs, nil
	}
	return msgs, tx.AckEvents(background(), sessionID, p.rung)
}

func owedEvents(owed []store.Owed, state func(o store.Owed) any, ack func(ctx context.Context, tx *store.Store, o store.Owed) (bool, error)) []Contribution {
	out := make([]Contribution, 0, len(owed))
	for _, o := range owed {
		out = append(out, Contribution{
			Parts: []loop.Part{{Type: "text", Text: o.Text}},
			State: state(o),
			Seq:   o.Seq,
			Ack:   func(ctx context.Context, tx *store.Store) (bool, error) { return ack(ctx, tx, o) },
		})
	}
	return out
}

// taskState 记于后台任务通知的 origin.state, 供控制台渲染任务卡片.
type taskState struct {
	TaskID      string `json:"task_id"`
	Status      string `json:"status,omitempty"`
	EndReason   string `json:"end_reason,omitempty"`
	Running     bool   `json:"running,omitempty"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Description string `json:"description,omitempty"`
}

// childNotifications 投递未等待父会话的子会话完成通知 (由 deliverTx 写入, 新一轮结果覆盖未送达结果).
type childNotifications struct{}

func (childNotifications) Owed(ctx context.Context, st *store.Store, sessionID int64) ([]Contribution, error) {
	owed, err := st.ChildNotifications(ctx, sessionID)
	return owedEvents(owed, func(o store.Owed) any {
		state := taskState{TaskID: childTask(o.ID).String()}
		if child, err := st.Session(ctx, o.ID); err == nil {
			state.Status, _ = childOutcome(child)
			state.EndReason, state.Running = child.EndReason, child.Status != session.Stopped
		}
		return state
	}, func(ctx context.Context, tx *store.Store, o store.Owed) (bool, error) {
		return tx.AckChildNotification(ctx, o.ID, o.Text)
	}), err
}

func (childNotifications) Discard(ctx context.Context, tx *store.Store, sessionID int64) error {
	return tx.DiscardChildNotifications(ctx, sessionID)
}

// shellNotifications 投递后台 shell 完成通知 (由 finishShell 写入).
type shellNotifications struct{}

func (shellNotifications) Owed(ctx context.Context, st *store.Store, sessionID int64) ([]Contribution, error) {
	owed, err := st.ShellNotifications(ctx, sessionID)
	return owedEvents(owed, func(o store.Owed) any {
		state := taskState{TaskID: shellTask(o.ID).String()}
		if sh, err := st.Shell(ctx, o.ID); err == nil {
			state.Status, _ = shellOutcome(sh)
			state.EndReason, state.ExitCode = sh.EndReason, sh.ExitCode
		}
		return state
	}, func(ctx context.Context, tx *store.Store, o store.Owed) (bool, error) {
		return tx.AckShellNotification(ctx, o.ID, o.Text)
	}), err
}

// Discard 一并作废 shell 完成通知与 Monitor 游标事件.
func (shellNotifications) Discard(ctx context.Context, tx *store.Store, sessionID int64) error {
	return tx.DiscardShellNotifications(ctx, sessionID)
}

// monitorDomain 投递 Monitor 输出文件的新增行: 消费偏移 (store.MonitorCursor) 与历史写入在单事务内推进, 若仍有未读输出则再次递增事件序号;
// 启动矫正按文件末尾续接 (见 recoverShells).
type monitorDomain struct{ workspaces Workspaces }

// monitorReadLimit 为单次拉取 Monitor 输出的字节上限.
const monitorReadLimit = 64 << 10

func (m monitorDomain) Owed(ctx context.Context, st *store.Store, sessionID int64) ([]Contribution, error) {
	cursors, err := st.MonitorCursors(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	out := make([]Contribution, 0, len(cursors))
	for _, c := range cursors {
		sh, err := st.Shell(ctx, c.ShellID)
		if err != nil {
			return nil, err
		}
		lines, next, more, err := m.read(ctx, sh, c)
		if err != nil {
			return nil, err
		}
		// 本次有推进或 shell 仍在运行时, 若仍有剩余输出则由 AdvanceMonitor 再次唤醒
		again := next > c.Delivered || sh.Status != session.ShellEnded
		e := Contribution{Seq: c.Seq, Ack: func(ctx context.Context, tx *store.Store) (bool, error) {
			return tx.AdvanceMonitor(ctx, c.ShellID, c.Delivered, next, min(1, len(lines)), again, monitorEvents)
		}}
		if len(lines) > 0 && c.Events < monitorEvents {
			e.Parts = []loop.Part{{Type: "text", Text: monitorNotice(sh, m.workspaces.OcellusPath(sh.WorkspaceID, sh.OutputPath()), lines, more, c.Events+1)}}
			e.State = taskState{TaskID: shellTask(sh.ID).String(), Description: shellName(sh)}
		}
		out = append(out, e)
	}
	return out, nil
}

func (m monitorDomain) read(ctx context.Context, sh *session.Shell, c store.MonitorCursor) (lines []string, next int64, more bool, err error) {
	root, err := m.workspaces.OcellusRoot(ctx, sh.WorkspaceID, false)
	if err != nil {
		return nil, c.Delivered, false, err
	}
	data, more, err := root.ReadRange(sh.OutputPath(), c.Delivered, monitorReadLimit)
	if err != nil {
		return nil, c.Delivered, false, err
	}
	lines, end := monitorChunk(data, sh.Status == session.ShellEnded && !more, more)
	return lines, c.Delivered + int64(end), more || end < len(data), nil
}

// monitorChunk 按末个换行切分非空行并截断至 monitorLine 字符; 已结束或无换行且读满 (more) 时消费整段.
func monitorChunk(data []byte, ended, more bool) (lines []string, used int) {
	used = bytes.LastIndexByte(data, '\n') + 1
	if ended || used == 0 && more {
		used = len(data)
	}
	for _, line := range strings.Split(strings.ToValidUTF8(string(data[:used]), "\uFFFD"), "\n") {
		if line = strings.TrimRight(line, "\r"); strings.TrimSpace(line) != "" {
			lines = append(lines, clip.Runes(line, monitorLine))
		}
	}
	return lines, used
}

func (monitorDomain) Discard(context.Context, *store.Store, int64) error {
	return nil // 随 shellNotifications.Discard 一并作废
}

// monitorNotice 组装无状态词的 <task-notification> (沿用 Claude Code 契约), 最多内联 monitorLines 行; 第 monitorEvents 次事件附截断说明.
func monitorNotice(sh *session.Shell, file string, lines []string, more bool, n int) string {
	var b strings.Builder
	b.WriteString(strings.Join(lines[:min(len(lines), monitorLines)], "\n"))
	if skipped := len(lines) - monitorLines; skipped > 0 {
		fmt.Fprintf(&b, "\n(%d more lines not listed; they are in the output file %s)", skipped, file)
	} else if more {
		fmt.Fprintf(&b, "\n(more output not listed; it is in the output file %s)", file)
	}
	if n == monitorEvents {
		fmt.Fprintf(&b, "\nThis is event %d, the last one delivered; the command keeps running and its output goes to %s.", monitorEvents, file)
	}
	ref := shellTask(sh.ID)
	return taskNotification{TaskID: ref.String(), ToolUseID: sh.ToolUseID, TaskType: ref.Type(), Summary: ctxml.CDATA{Text: monitorSummary(sh)}, Event: optionalCDATA(b.String())}.String()
}

// oweChildNotification 将子会话轮末回复 (上限 MaxToolOutput) 写入待投递通知并递增父会话事件序号.
func (h *Harness) oweChildNotification(tx *store.Tx, receiver int64, child *session.Session) error {
	text := childNotification(child, clip.Runes(cmp.Or(strings.TrimSpace(roundReply(tx.Store, child)), "(no output)"), h.cfg().MaxToolOutput)).String()
	seq, err := tx.RingSession(background(), receiver)
	if err != nil {
		return err
	}
	if err := tx.OweChildNotification(background(), child.ID, text, seq); err != nil {
		return fmt.Errorf("record the result of child session %d: %w", child.ID, err)
	}
	return nil
}
