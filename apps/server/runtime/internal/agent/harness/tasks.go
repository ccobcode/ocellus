package harness

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

// 后台任务标识 (沿用 Claude Code 契约): 子会话写作 "<id>", 后台 shell 与 Monitor 写作 "b<id>"; 解析与格式化集中于 taskRef.
type taskRef struct {
	Shell bool
	ID    int64
}

func childTask(id int64) taskRef { return taskRef{ID: id} }
func shellTask(id int64) taskRef { return taskRef{Shell: true, ID: id} }

func (t taskRef) String() string {
	if t.Shell {
		return "b" + strconv.FormatInt(t.ID, 10)
	}
	return strconv.FormatInt(t.ID, 10)
}

// Type 返回 <task-type> 取值: local_agent 或 local_bash.
func (t taskRef) Type() string {
	if t.Shell {
		return "local_bash"
	}
	return "local_agent"
}

// Kind 返回 hook background_tasks.type 取值.
func (t taskRef) Kind() string {
	if t.Shell {
		return "shell"
	}
	return "subagent"
}

func parseTaskRef(s string) (taskRef, bool) {
	s = strings.TrimSpace(s)
	digits, shell := strings.CutPrefix(s, "b")
	n, err := strconv.ParseInt(digits, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != digits {
		return taskRef{}, false
	}
	return taskRef{Shell: shell, ID: n}, true
}

func taskStopDef() tool.Def {
	type input struct {
		TaskID string `json:"task_id" jsonschema:"The ID of the background task to stop"`
	}
	return tool.Typed(tool.Def{
		Name: "TaskStop",
		Description: "- Stops a running background task by its ID\n" +
			"- Takes a task_id parameter identifying the task to stop: a background shell or Monitor started with Bash or Monitor (b17), or a child session you spawned (42)\n" +
			"- Stopping a child session also stops the sessions it spawned; you can still continue it later with SendMessage\n" +
			"- The stopped task's notification (status stopped) is delivered before your next step\n" +
			"- Returns a success or failure status\n" +
			"- Use this tool when you need to terminate a long-running task",
		// 停止子树或回收进程均含等待宽限期, 使用更长超时.
		Timeout: 10 * time.Minute,
	}, func(ctx context.Context, env tool.Env, in input) tool.Result {
		e := env.(*sessionEnv)
		ref, ok := parseTaskRef(in.TaskID)
		if !ok {
			return tool.Errorf("No task found with ID: %s", in.TaskID)
		}
		if ref.Shell {
			return e.stopShellTask(ctx, ref)
		}
		return e.stopChildTask(ctx, ref)
	})
}

func (e *sessionEnv) stopShellTask(ctx context.Context, ref taskRef) tool.Result {
	sh, err := e.h.st.Shell(ctx, ref.ID)
	if errors.Is(err, store.ErrNotFound) {
		return tool.Errorf("No task found with ID: %s", ref)
	}
	if err != nil {
		return tool.Errorf("Could not read task %s: %v", ref, err)
	}
	if sh.SessionID != e.s.ID {
		return tool.Errorf("Task %s is owned by another session; you can stop only the tasks you started.", ref)
	}
	if sh.Status == session.ShellEnded {
		status, _ := shellOutcome(sh)
		return tool.Errorf("Task %s is not running (status: %s)", ref, status)
	}
	if _, err := e.h.stopShell(ctx, sh); err != nil {
		return tool.Errorf("Could not stop task %s: %v", ref, err)
	}
	return tool.Text(fmt.Sprintf("Successfully stopped task: %s (%s)", ref, oneLine(sh.Command)))
}

func (e *sessionEnv) stopChildTask(ctx context.Context, ref taskRef) tool.Result {
	child, err := e.h.st.Session(ctx, ref.ID)
	if errors.Is(err, store.ErrNotFound) {
		return tool.Errorf("No task found with ID: %s", ref)
	}
	if err != nil {
		return tool.Errorf("Could not read task %s: %v", ref, err)
	}
	if child.ParentSessionID == nil || *child.ParentSessionID != e.s.ID {
		return tool.Errorf("Task %s is owned by another session; you can stop only the tasks you started.", ref)
	}
	if child.Status == session.Stopped && !child.Stopping() {
		return tool.Errorf("Task %s is not running (status: %s)", ref, child.Status)
	}
	if err := e.h.Stop(ctx, child.ID); err != nil {
		return tool.Errorf("Could not stop task %s: %v", ref, err)
	}
	return tool.Text(fmt.Sprintf("Successfully stopped task: %s (%s)", ref, summaryName(child.Title, "#"+ref.String())))
}
