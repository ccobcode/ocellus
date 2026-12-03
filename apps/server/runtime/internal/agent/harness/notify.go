package harness

import (
	"cmp"
	"fmt"
	"strings"

	"github.com/ccobcode/ocellus/runtime/internal/agent/ctxml"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 后台任务完成通知 (<task-notification>, 沿用 Claude Code 契约): 状态取 completed/failed/stopped,
// 结束原因与退出码置入 summary, <result> 仅含回复或输出尾部, <event> 为 Monitor 新增行.

func summaryName(name, fallback string) string {
	if name = strings.TrimSpace(oneLine(name)); name == "" {
		return fallback
	}
	return clip.Runes(name, 200)
}

func childNotification(child *session.Session, reply string) taskNotification {
	ref := childTask(child.ID)
	status, summary := childOutcome(child)
	return taskNotification{TaskID: ref.String(), ToolUseID: child.ParentToolUseID, TaskType: ref.Type(), Status: status, Summary: ctxml.CDATA{Text: summary}, Result: optionalCDATA(reply)}
}

// childOutcome 映射子会话结束原因至通知状态与 summary (沿用 Claude Code 措辞); 轮次/时间超限标为 partial result, 未停止时标明仍在等待自身后台工作.
func childOutcome(child *session.Session) (status, summary string) {
	name := fmt.Sprintf("Agent %q", summaryName(child.Title, fmt.Sprintf("#%d", child.ID)))
	switch loop.EndReason(child.EndReason) {
	case loop.EndNatural:
		if child.Status != session.Stopped {
			return "completed", name + " is waiting on its own background work"
		}
		return "completed", name + " finished"
	case loop.EndMaxTurns:
		return "completed", name + " stopped at its turn limit (partial result)"
	case loop.EndAPIError:
		msg := "Unknown error"
		if child.ErroredAt != nil && strings.TrimSpace(child.Error) != "" {
			msg = clip.Runes(oneLine(child.Error), 300)
		}
		return "failed", name + " failed: " + msg
	case loop.EndTimeout:
		return "stopped", name + " was stopped at its time limit (partial result)"
	case loop.EndHookStop:
		return "stopped", name + " was stopped by a hook"
	case endInputBlocked:
		return "stopped", name + " was stopped: a hook blocked its input"
	case EndRestart:
		return "stopped", name + " was stopped by an Ocellus restart"
	}
	return "stopped", name + " was stopped"
}

func shellName(sh *session.Shell) string {
	return summaryName(cmp.Or(strings.TrimSpace(sh.Description), sh.Command), fmt.Sprintf("#%d", sh.ID))
}

// shellNotification 构造后台 shell/Monitor 完成通知, 附加输出文件路径与可选收尾说明 note.
func shellNotification(sh *session.Shell, file, tail, note string) taskNotification {
	ref := shellTask(sh.ID)
	status, summary := shellOutcome(sh)
	if note != "" {
		summary += ". " + note
	}
	return taskNotification{
		TaskID: ref.String(), ToolUseID: sh.ToolUseID, TaskType: ref.Type(), OutputFile: file, Status: status, Summary: ctxml.CDATA{Text: summary},
		Result: optionalCDATA(cmp.Or(strings.TrimSpace(tail), "(no output kept in memory; read the output file)")),
	}
}

// shellOutcome 映射后台 shell/Monitor 结束原因至状态与 summary (沿用 Claude Code 措辞):
// 非零退出码或执行环境丢失为 failed, 超时/超限/重启/手动停止为 stopped.
func shellOutcome(sh *session.Shell) (status, summary string) {
	exit := ""
	if sh.ExitCode != nil {
		exit = fmt.Sprintf(" (exit code %d)", *sh.ExitCode)
	}
	name := fmt.Sprintf("Background command %q", shellName(sh))
	if sh.Monitor {
		name = fmt.Sprintf("Monitor %q", shellName(sh))
	}
	switch loop.EndReason(sh.EndReason) {
	case loop.EndNatural:
		switch {
		case sh.ExitCode != nil && *sh.ExitCode != 0 && sh.Monitor:
			return "failed", name + " script failed" + exit
		case sh.ExitCode != nil && *sh.ExitCode != 0:
			return "failed", fmt.Sprintf("%s failed with exit code %d", name, *sh.ExitCode)
		case sh.Monitor:
			return "completed", name + " stream ended"
		}
		return "completed", name + " completed" + exit
	case loop.EndTimeout:
		return "stopped", name + " was stopped after reaching its background time limit"
	case endOutputLimit:
		return "stopped", name + " was stopped because its output exceeded the size limit"
	case EndRestart:
		return "stopped", name + " was stopped by an Ocellus restart"
	case endLost:
		return "failed", name + " failed: its execution environment is gone"
	}
	return "stopped", name + " was stopped"
}

func monitorSummary(sh *session.Shell) string {
	return fmt.Sprintf("Monitor event: %q", shellName(sh))
}
