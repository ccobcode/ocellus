package harness

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// 后台 shell (含 Bash 后台命令与 Monitor): 转入后台后由 shell 单元独立运行至结束, 结束记录与通知同事务落库, 且在 stop 时先于所属会话终止.

// 后台 shell 专属结束原因 (其余沿用 loop.EndReason).
const (
	endOutputLimit loop.EndReason = "output_limit"
	endLost        loop.EndReason = "lost"
)

var (
	errBashTimeout      = errors.New("the command timed out")
	errShellTimeout     = errors.New("the command reached its background time limit")
	errShellOutputLimit = errors.New("the command's output exceeded the limit")
	// ErrTooManyShells 表示工作空间运行中的后台 shell 数达到上限.
	ErrTooManyShells = store.ErrTooManyShells
	// ErrNoForegroundShell 表示会话无运行中的前台命令可转入后台.
	ErrNoForegroundShell = errors.New("no foreground command is running")
)

// 环境变量进程标记 (子孙进程含 setsid/nohup 均继承), 供 Reap 回收; 启动时后台记录尚未创建, 故调用标记采用 toolUseID.
func callMark(toolUseID string) string { return "OCELLUS_CALL=" + toolUseID }
func sessionMark(id int64) string      { return "OCELLUS_SESSION=" + strconv.FormatInt(id, 10) }

const (
	memHead             = 1 << 20 // 前台内存保留的输出头部, 转入后台时落盘
	tailKeep            = 1 << 18 // 内存常驻的输出尾部, 供完成通知截取
	outputFrameEvery    = time.Second
	outputFrameBytes    = 4096
	reapTimeout         = 30 * time.Second
	housekeepingTimeout = 30 * time.Second
)

// shellOutput 缓存命令输出: 前台驻留内存, 后台追加至输出文件, 尾部常驻内存; 超限时触发 over 并丢弃后续输出.
type shellOutput struct {
	limit int64
	over  func()
	mu    sync.Mutex
	total int64
	// 受 mu 保护; lineEnd 为最后换行符后的累计字节偏移, 供 Monitor 检测新整行.
	lineEnd int64
	head    []byte
	tail    []byte
	file    io.WriteCloser
	done    bool
}

func (o *shellOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := len(p)
	o.total += int64(n)
	if o.total > o.limit {
		if !o.done {
			o.done = true
			o.over()
		}
		return n, nil
	}
	if i := bytes.LastIndexByte(p, '\n'); i >= 0 {
		o.lineEnd = o.total - int64(n) + int64(i) + 1
	}
	if o.file != nil {
		if _, err := o.file.Write(p); err != nil {
			slog.Warn("background shell: write the output file; later output keeps only the tail", "err", err)
			_ = o.file.Close()
			o.file = nil
		}
	} else if room := memHead - len(o.head); room > 0 {
		o.head = append(o.head, p[:min(room, n)]...)
	}
	o.tail = append(o.tail, p...)
	if len(o.tail) > 2*tailKeep {
		o.tail = append(o.tail[:0], o.tail[len(o.tail)-tailKeep:]...)
	}
	return n, nil
}

func (o *shellOutput) lines() (lineEnd, total int64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.lineEnd, o.total
}

func (o *shellOutput) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.ToValidUTF8(o.memory(), "\uFFFD")
}

func (o *shellOutput) memory() string {
	if o.total <= int64(len(o.head)) {
		return string(o.head)
	}
	return string(o.head) + "\n... (output too long; the middle is omitted)\n" + string(o.tail[max(0, len(o.tail)-tailKeep):])
}

func (o *shellOutput) tailText(n int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	r := []rune(strings.ToValidUTF8(string(o.tail), "\uFFFD"))
	return string(r[max(0, len(r)-n):])
}

// latest 取输出末尾至多 n 字节并按 UTF-8 字符边界对齐, 避免每秒推送时解码整段尾部.
func (o *shellOutput) latest(n int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	b := o.tail[max(0, len(o.tail)-n):]
	for len(b) > 0 && !utf8.RuneStart(b[0]) {
		b = b[1:]
	}
	return strings.ToValidUTF8(string(b), "\uFFFD")
}

// spool 将已有内存输出写入输出文件并切换后续写入为文件追加.
func (o *shellOutput) spool(root *fsx.Root, path string) error {
	if root == nil {
		return errors.New("the workspace directory is not available")
	}
	f, err := root.OpenAppend(path)
	if err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if _, err := io.WriteString(f, o.memory()); err != nil {
		_ = f.Close()
		return err
	}
	o.file = f
	return nil
}

func (o *shellOutput) close() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.file != nil {
		_ = o.file.Close()
		o.file = nil
	}
}

// shellExec 表示运行中的 Bash 或 Monitor 命令; 转入后台后由 superviseShell 接管并复用原连接.
type shellExec struct {
	h    *Harness
	s    *session.Session
	box  *sandbox.Box
	root *fsx.Root
	in   bashInput
	call string

	ctx    context.Context
	cancel context.CancelCauseFunc
	out    *shellOutput

	res    sandbox.Result
	exited chan struct{} // 进程退出后关闭, res 可读

	moves   chan chan error // 手动转后台请求, 仅前台等待消费
	settled chan struct{}   // 工具返回时关闭, 停止接收 moves

	// Monitor 事件泵完成末次投递后关闭, 保证完成通知排在末次事件后.
	pumped   chan struct{}
	shell    atomic.Pointer[session.Shell]
	finished chan struct{} // shell 单元退出后关闭, summary 可读
	summary  string
}

// startExec 启动命令进程; ctx 独立于工具调用以便后台命令跨轮存活.
func (h *Harness) startExec(e *sessionEnv, in bashInput, call string) (*shellExec, error) {
	ws := e.Workspace()
	box := ws.Box()
	if box == nil {
		return nil, errors.New("the workspace has no execution environment available")
	}
	ctx, cancel := context.WithCancelCause(background())
	x := &shellExec{
		h: h, s: e.s, box: box, root: ws.Ocellus(), in: in, call: call, ctx: ctx, cancel: cancel,
		exited: make(chan struct{}), moves: make(chan chan error), settled: make(chan struct{}), finished: make(chan struct{}),
	}
	x.out = &shellOutput{limit: h.cfg().MaxShellOutput, over: func() { cancel(errShellOutputLimit) }}
	if in.monitor {
		x.pumped = make(chan struct{})
	}
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		cancel(nil)
		return nil, ErrClosed
	}
	h.execs[x] = struct{}{}
	h.wg.Add(1)
	h.mu.Unlock()
	go func() {
		defer h.wg.Done()
		defer close(x.exited)
		defer Guard("shell")
		x.res = box.Run(ctx, sandbox.Exec{Command: in.Command, Marks: []string{callMark(call), sessionMark(e.s.ID)}, Out: x.out})
	}()
	return x, nil
}

func (h *Harness) dropExec(x *shellExec) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.execs, x)
	if sh := x.shell.Load(); sh != nil {
		delete(h.shells, sh.ID)
	}
}

// toBackground 将命令转入后台: 同事务校验轮状态并落库, 转存输出文件并启动 shell 单元 (limit 为后台时限).
func (x *shellExec) toBackground(limit time.Duration) (*session.Shell, error) {
	h := x.h
	sh := &session.Shell{SessionID: x.s.ID, WorkspaceID: x.s.WorkspaceID, ToolUseID: x.call, Command: x.in.Command, Description: x.in.Description, Monitor: x.in.monitor}
	err := h.st.InTx(background(), func(tx *store.Tx) error {
		p, err := tx.Session(background(), x.s.ID)
		if err != nil {
			return err
		}
		// 与派生子会话一致, 要求调用所在轮次仍开放 (见 roundOpen), 阻断已停止轮次的迟到后台化.
		if !roundOpen(p, x.s.Round) {
			return store.ErrStopping
		}
		return tx.CreateShell(background(), sh, h.cfg().MaxRunningShells)
	})
	if err != nil {
		return nil, err
	}
	if err := x.out.spool(x.root, sh.OutputPath()); err != nil {
		slog.Warn("background shell: open the output file; output keeps only the tail", "shell", sh.ID, "err", err)
	}
	x.shell.Store(sh)
	h.mu.Lock()
	h.shells[sh.ID] = x
	h.wg.Add(1)
	h.mu.Unlock()
	go h.superviseShell(x, sh, limit)
	if x.pumped != nil {
		h.wg.Add(1)
		go h.pumpMonitor(x, sh)
	}
	return sh, nil
}

// superviseShell 是后台 shell 结束记录的唯一写入方: 等待退出或超时, 回收残留进程, 落库通知并按保留上限清理输出文件.
func (h *Harness) superviseShell(x *shellExec, sh *session.Shell, limit time.Duration) {
	defer h.wg.Done()
	defer Guard("shell")
	defer close(x.finished)
	defer h.dropExec(x)
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-x.exited:
	case <-timer.C:
		x.cancel(fmt.Errorf("%w %s", errShellTimeout, limit))
		<-x.exited
	}
	if x.pumped != nil {
		<-x.pumped
	}
	defer x.out.close()
	cause := context.Cause(x.ctx)
	if errors.Is(cause, errShutdown) {
		return // 关闭阶段仅终止进程, 跳过落库, 现场留待启动矫正
	}
	end, exit, note := x.outcome(cause, limit)
	if err := h.reapMark(sh.WorkspaceID, callMark(sh.ToolUseID), x.box); err != nil {
		note = strings.Join(slices.DeleteFunc([]string{note, "Reaping its processes failed; they may still be running: " + err.Error()}, func(s string) bool { return s == "" }), ". ")
	}
	_, total := x.out.lines()
	x.summary = h.finishShell(sh, end, exit, x.out.tailText(h.cfg().MaxToolOutput), note, min(total, x.out.limit)) // 超过上限的输出未写入文件
	h.purgeShellOutputs(sh.WorkspaceID)
}

func (x *shellExec) outcome(cause error, limit time.Duration) (loop.EndReason, *int, string) {
	switch {
	case errors.Is(cause, loop.ErrStop):
		return loop.EndStop, nil, ""
	case errors.Is(cause, errShellTimeout):
		return loop.EndTimeout, nil, fmt.Sprintf("The limit is %s", limit)
	case errors.Is(cause, errShellOutputLimit):
		return endOutputLimit, nil, fmt.Sprintf("The limit is %d bytes", x.h.cfg().MaxShellOutput)
	case x.res.Err != nil:
		return endLost, nil, x.res.Err.Error()
	}
	code := x.res.ExitCode
	return loop.EndNatural, &code, ""
}

// reapRetry 限制回收重试次数, 避免沙箱不可用时拖慢 stop 与删除.
var reapRetry = backoff.Policy{Initial: 200 * time.Millisecond, Max: 400 * time.Millisecond, Attempts: 3}

// reapMark 按进程标记回收沙箱残留进程; box 为 nil (重启矫正) 时经 Workspaces 回收且不新建容器.
func (h *Harness) reapMark(workspaceID int64, mark string, box *sandbox.Box) error {
	return backoff.Do(background(), reapRetry, func(int) error {
		ctx, cancel := context.WithTimeout(background(), reapTimeout)
		defer cancel()
		if box != nil {
			return box.Reap(ctx, mark)
		}
		return h.workspaces.Reap(ctx, workspaceID, mark)
	})
}

// finishShell 在锁住所属会话行的事务内幂等写入结束记录与通知: 会话停止中时仅落库结束记录; 否则递增通知序号 (RingSession) 并挂载完成通知.
// Monitor 同时按 output 字节位置记录末段未送达事件, 排在完成通知前.
func (h *Harness) finishShell(sh *session.Shell, end loop.EndReason, exit *int, tail, note string, output int64) string {
	var text string
	var wake bool
	err := backoff.Do(background(), writeRetry, func(int) error {
		text, wake = "", false
		return h.st.InTx(background(), func(tx *store.Tx) error {
			owner, err := tx.Session(background(), sh.SessionID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			ended, err := tx.EndShell(background(), sh.ID, string(end), exit)
			if err != nil || ended == nil {
				return err
			}
			text = shellNotification(ended, h.outputFile(ended), clip.Runes(tail, h.cfg().MaxToolOutput), note).String()
			if owner.Stopping() {
				return nil
			}
			wake = true
			if ended.Monitor { // 含末行无换行尾部; 落库顺序确保事件排在完成通知前
				if _, err := tx.ObserveMonitor(background(), ended.ID, owner.ID, output, monitorEvents); err != nil {
					return err
				}
			}
			seq, err := tx.RingSession(background(), owner.ID)
			if err != nil {
				return err
			}
			return tx.OweShellNotification(background(), ended.ID, text, seq)
		})
	})
	if err != nil {
		slog.Error("background shell: write the end record, retries exhausted; reconciled on next start", "shell", sh.ID, "err", err)
		return ""
	}
	if wake {
		h.wake(sh.SessionID)
	}
	return text
}

// MaxBashTimeout 为前台命令超时上限 (同 Claude Code: 600000ms).
const MaxBashTimeout = 10 * time.Minute

type bashInput struct {
	Command         string `json:"command" jsonschema:"The command to execute"`
	Timeout         int    `json:"timeout,omitempty" jsonschema:"Optional timeout in milliseconds (max 600000 for a foreground command)"`
	Description     string `json:"description,omitempty" jsonschema:"Clear, concise description of what this command does in active voice."`
	RunInBackground bool   `json:"run_in_background,omitempty" jsonschema:"Set to true to run this command in the background."`
	// monitor 标识由 Monitor 工具发起, 按行输出事件.
	monitor bool
}

func (bashInput) RefineSchema(s *jsonschema.Schema) {
	t := s.Properties["timeout"]
	t.Minimum, t.Maximum = jsonschema.Ptr(float64(1)), jsonschema.Ptr(float64(MaxBashTimeout.Milliseconds()))
}

func bashDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Bash",
		Description: "Executes a given bash command and returns its output.\n\n" +
			"The command runs in the workspace's execution environment; shell state does not persist between calls. " +
			"A foreground command that has not finished within its timeout (default 2 minutes) moves to the background and keeps running. " +
			"Set run_in_background to start it in the background at once. A background command returns its task ID and output file, and you are notified when it completes; stop it with TaskStop. " +
			"Background commands run for at most the background time limit set in Ocellus. " +
			"Do not wait with a leading long sleep: to wait for a condition, use Monitor with an until-loop; to wait for a command you started, use run_in_background.",
		// Bash 自行处理前台超时 (超时转入后台), 仅受本轮运行超时取消约束.
		NoTimeout: true,
	}, bashCall)
}

func bashCall(ctx context.Context, env tool.Env, in bashInput) tool.Result {
	e := env.(*sessionEnv)
	h := e.h
	if strings.TrimSpace(in.Command) == "" {
		return tool.Errorf("command is empty")
	}
	if !in.RunInBackground {
		if sleep := leadingSleep(in.Command); sleep != "" {
			return tool.Errorf("Blocked: %s. To wait for a condition, use Monitor with an until-loop (e.g. `until <check>; do sleep 2; done`). "+
				"To wait for a command you started, use run_in_background: true. Do not chain shorter sleeps to work around this block.", sleep)
		}
	}
	x, err := h.startExec(e, in, loop.ToolUseIDFrom(ctx))
	if err != nil {
		return tool.Errorf("%v", err)
	}
	defer close(x.settled)
	if in.RunInBackground {
		sh, err := x.toBackground(h.cfg().DefaultShellTimeout)
		if err != nil {
			x.abort(err)
			return tool.Errorf("Could not start the command in the background: %v", err)
		}
		return tool.Text(fmt.Sprintf("Command running in background with ID: %s. Output is being written to: %s. You will be notified when it completes.", shellTask(sh.ID), h.outputFile(sh)))
	}
	return x.foreground(ctx)
}

// longSleep 为前台命令开头 sleep 的拦截阈值 (秒, 同 Claude Code).
const longSleep = 25

var sleepHead = regexp.MustCompile(`^\s*sleep\s+(\d+(?:\.\d*)?)\s*(?:(?:&&|\|\||;|\n)\s*([\s\S]*))?$`)

// leadingSleep 识别前台命令开头的长 sleep 描述 (同 Claude Code 格式), 未命中返回空串.
func leadingSleep(command string) string {
	m := sleepHead.FindStringSubmatch(command)
	if m == nil {
		return ""
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil || n < longSleep {
		return ""
	}
	if rest := strings.TrimSpace(m[2]); rest != "" {
		return fmt.Sprintf("sleep %s followed by: %s", m[1], rest)
	}
	return "standalone sleep " + m[1]
}

func (h *Harness) foregroundWait(timeoutMS int) time.Duration {
	if timeoutMS <= 0 {
		return h.cfg().DefaultBashTimeout
	}
	return time.Duration(timeoutMS) * time.Millisecond
}

// foreground 监视前台命令至退出, 超时/手动转后台或被轮次中断; 转后台后的时限按 DefaultShellTimeout 重新起算.
func (x *shellExec) foreground(ctx context.Context) tool.Result {
	h := x.h
	wait := h.foregroundWait(x.in.Timeout)
	timer := time.NewTimer(wait)
	defer timer.Stop()
	frames := time.NewTicker(outputFrameEvery)
	defer frames.Stop()
	for {
		select {
		case <-x.exited:
			return x.foregroundResult()
		case <-frames.C:
			if out := x.out.latest(outputFrameBytes); out != "" {
				h.say(Feedback{Kind: "output", SessionID: x.s.ID, ToolUseID: x.call, Output: out})
			}
		case <-ctx.Done():
			x.abort(context.Cause(ctx))
			return tool.Errorf("The command was interrupted.")
		case <-timer.C:
			secs := max(1, int(wait.Round(time.Second)/time.Second))
			sh, err := x.toBackground(h.cfg().DefaultShellTimeout)
			if err != nil {
				x.abort(errBashTimeout)
				return tool.Errorf("Command did not complete within its %ds timeout and could not move to the background, so it was terminated: %v", secs, err)
			}
			return tool.Text(fmt.Sprintf("Command did not complete within its %ds timeout and was moved to the background (ID: %s). Output is being written to: %s. You will be notified when it completes.",
				secs, shellTask(sh.ID), h.outputFile(sh)))
		case reply := <-x.moves:
			sh, err := x.toBackground(h.cfg().DefaultShellTimeout)
			reply <- err
			if err != nil {
				continue // 手动转后台失败时命令继续留在前台
			}
			return tool.Text(fmt.Sprintf("Command was manually backgrounded by user with ID: %s. Output is being written to: %s. You will be notified when it completes.",
				shellTask(sh.ID), h.outputFile(sh)))
		}
	}
}

// abort 终止前台命令并同步等待进程退出与资源释放.
func (x *shellExec) abort(cause error) {
	x.cancel(cause)
	<-x.exited
	x.out.close()
	x.h.dropExec(x)
}

// foregroundResult 按 Claude Code 格式封装前台命令结果 (非零退出码附加 Exit code N 并标为错误).
func (x *shellExec) foregroundResult() tool.Result {
	x.h.dropExec(x)
	cause := context.Cause(x.ctx)
	if errors.Is(cause, errShellOutputLimit) {
		return tool.Errorf("Command killed: its output exceeded %d bytes\n%s", x.h.cfg().MaxShellOutput, x.out.text())
	}
	if x.res.Err != nil {
		return tool.Errorf("%s", strings.TrimSpace(x.out.text()+"\nThe execution environment failed: "+x.res.Err.Error()))
	}
	out := strings.TrimRight(x.out.text(), "\n")
	if x.res.ExitCode != 0 {
		return tool.Errorf("%s", strings.TrimSpace(out+fmt.Sprintf("\nExit code %d", x.res.ExitCode)))
	}
	return tool.Text(out)
}

// stopShell 终止运行中的后台 shell 并等待单元退出; 无运行单元 (重启续停) 时直接按标记回收进程并落库.
func (h *Harness) stopShell(ctx context.Context, sh *session.Shell) (string, error) {
	x := h.shellExecOf(sh.ID)
	if x == nil {
		return h.stopOrphanShell(sh), nil
	}
	x.cancel(loop.ErrStop)
	return x.awaitFinished(ctx)
}

func (x *shellExec) awaitFinished(ctx context.Context) (string, error) {
	select {
	case <-x.finished:
		return x.summary, nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func (h *Harness) stopOrphanShell(sh *session.Shell) string {
	note := ""
	if err := h.reapMark(sh.WorkspaceID, callMark(sh.ToolUseID), nil); err != nil {
		note = "Reaping its processes failed; they may still be running: " + err.Error()
	}
	return h.finishShell(sh, loop.EndStop, nil, "", note, 0)
}

func (h *Harness) shellExecOf(id int64) *shellExec {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.shells[id]
}

// stopShells 先终止会话全部后台 shell, 再按会话标记回收残留进程 (含前台 Bash 启动的后台子进程).
func (h *Harness) stopShells(ctx context.Context, s *session.Session) error {
	running, err := h.st.RunningShells(ctx, s.ID)
	if err != nil {
		return err
	}
	var live []*shellExec
	for _, sh := range running {
		if x := h.shellExecOf(sh.ID); x != nil {
			x.cancel(loop.ErrStop)
			live = append(live, x)
		} else {
			h.stopOrphanShell(sh)
		}
	}
	for _, x := range live {
		if _, err := x.awaitFinished(ctx); err != nil {
			return err
		}
	}
	h.reapSessions([]*session.Session{s})
	return nil
}

// reapSessions 按会话标记回收残留进程 (覆盖已停止会话前台 Bash 遗留的后台进程), 失败仅告警.
func (h *Harness) reapSessions(sessions []*session.Session) {
	for _, s := range sessions {
		if err := h.reapMark(s.WorkspaceID, sessionMark(s.ID), nil); err != nil {
			slog.Warn("reap processes on stop", "session", s.ID, "err", err)
		}
	}
}

// StopShell 幂等终止指定后台 shell 并正常投递完成通知.
func (h *Harness) StopShell(ctx context.Context, id int64) error {
	sh, err := h.st.Shell(ctx, id)
	if err != nil {
		return err
	}
	if sh.Status == session.ShellEnded {
		return nil
	}
	_, err = h.stopShell(ctx, sh)
	return err
}

// MoveToBackground 将会话运行中的前台命令转入后台, 返回转移数; 无前台命令返回 ErrNoForegroundShell, 达上限时保留在前台并返回错误.
func (h *Harness) MoveToBackground(ctx context.Context, sessionID int64) (int, error) {
	h.mu.Lock()
	var fg []*shellExec
	for x := range h.execs {
		if x.s.ID == sessionID && x.shell.Load() == nil {
			fg = append(fg, x)
		}
	}
	h.mu.Unlock()
	moved := 0
	var errs []error
	for _, x := range fg {
		reply := make(chan error, 1)
		select {
		case x.moves <- reply:
		case <-x.exited:
			continue
		case <-x.settled:
			continue
		case <-ctx.Done():
			return moved, ctx.Err()
		}
		select {
		case err := <-reply:
			if err != nil {
				errs = append(errs, err)
			} else {
				moved++
			}
		case <-ctx.Done():
			return moved, ctx.Err()
		}
	}
	if err := errors.Join(errs...); err != nil {
		return moved, err
	}
	if moved == 0 {
		return 0, ErrNoForegroundShell
	}
	return moved, nil
}

// outputFile 返回后台 shell 输出文件在会话视角下的绝对路径.
func (h *Harness) outputFile(sh *session.Shell) string {
	return h.workspaces.OcellusPath(sh.WorkspaceID, sh.OutputPath())
}

func (h *Harness) purgeShellOutputs(workspaceID int64) {
	ctx, cancel := context.WithTimeout(background(), housekeepingTimeout)
	defer cancel()
	if err := h.PurgeShellOutputs(ctx, workspaceID); err != nil {
		slog.Warn("remove the workspace's background shell output files", "workspace", workspaceID, "err", err)
	}
}

// PurgeShellOutputs 清理超出保留数的已结束 shell 输出文件 (保留库记录) 以及无对应记录的孤立文件; 目录不存在直接返回.
func (h *Harness) PurgeShellOutputs(ctx context.Context, workspaceID int64) error {
	root, err := h.workspaces.OcellusRoot(ctx, workspaceID, false)
	if err != nil {
		if fsx.IsNotExist(err) {
			return nil
		}
		return err
	}
	if root == nil {
		return nil
	}
	expired, err := h.st.ExpiredShellOutputs(ctx, workspaceID, h.cfg().KeepShellOutputs)
	if err != nil {
		return err
	}
	var purged []int64
	var errs []error
	for _, id := range expired {
		if err := root.Delete(session.ShellOutputPath(id)); err != nil {
			errs = append(errs, err)
			continue
		}
		purged = append(purged, id)
	}
	if err := h.st.MarkShellOutputsPurged(ctx, purged); err != nil {
		errs = append(errs, err)
	}
	entries, err := root.List(session.ShellOutputDir)
	if err != nil {
		if !fsx.IsNotExist(err) {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}
	var ids []int64
	byID := map[int64]string{}
	for _, entry := range entries {
		// 目录在沙箱内可写, 仅清理符合 "<id>.output" 命名的受管文件.
		if num, ok := strings.CutSuffix(entry.Name, ".output"); ok {
			if id, err := strconv.ParseInt(num, 10, 64); err == nil && id > 0 && strconv.FormatInt(id, 10) == num {
				ids = append(ids, id)
				byID[id] = session.ShellOutputDir + "/" + entry.Name
			}
		}
	}
	slices.Sort(ids)
	known, err := h.st.ExistingShells(ctx, ids)
	if err != nil {
		errs = append(errs, err)
		return errors.Join(errs...)
	}
	for _, id := range ids {
		if !known[id] {
			if err := root.Delete(byID[id]); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

// recoverShells 在重启矫正时将运行中后台 shell 按 restart 结束并附带输出尾部与未达 Monitor 事件; 返回待异步回收的列表.
func (h *Harness) recoverShells(ctx context.Context) ([]*session.Shell, error) {
	running, err := h.st.AllRunningShells(ctx)
	if err != nil {
		return nil, err
	}
	const note = "It may have finished while Ocellus was down"
	for _, sh := range running {
		size, tail := h.outputEnd(ctx, sh)
		h.finishShell(sh, EndRestart, nil, tail, note, size)
	}
	return running, nil
}

// outputEnd 读取后台 shell 输出文件大小与末尾 MaxToolOutput 字符, 读取失败返回零值并告警.
func (h *Harness) outputEnd(ctx context.Context, sh *session.Shell) (int64, string) {
	root, err := h.workspaces.OcellusRoot(ctx, sh.WorkspaceID, false)
	if err != nil || root == nil {
		slog.Warn("background shell: read the output file after restart", "shell", sh.ID, "err", err)
		return 0, ""
	}
	_, size, err := root.File(sh.OutputPath())
	if err != nil {
		slog.Warn("background shell: read the output file after restart", "shell", sh.ID, "err", err)
		return 0, ""
	}
	limit := int64(h.cfg().MaxToolOutput) * utf8.UTFMax
	data, _, err := root.ReadRange(sh.OutputPath(), max(0, size-limit), limit)
	if err != nil {
		slog.Warn("background shell: read the output file after restart", "shell", sh.ID, "err", err)
		return size, ""
	}
	r := []rune(strings.ToValidUTF8(string(data), "\uFFFD"))
	return size, string(r[max(0, len(r)-h.cfg().MaxToolOutput):])
}

func (h *Harness) reapRecovered(shells []*session.Shell) {
	if len(shells) == 0 {
		return
	}
	h.wg.Go(func() {
		defer Guard("shell")
		for _, sh := range shells {
			if h.isClosed() {
				return
			}
			if err := h.reapMark(sh.WorkspaceID, callMark(sh.ToolUseID), nil); err != nil {
				slog.Warn("reap a background shell's processes after restart", "shell", sh.ID, "err", err)
			}
		}
	})
}

const (
	monitorEvery = 2 * time.Second
	monitorLines = 50
	monitorLine  = 500
	// monitorEvents 为单个 Monitor 的事件推送上限; 达到上限后命令与文件写入继续, 停止推送事件.
	monitorEvents = 100
)

// Monitor 时限默认值与上限 (毫秒, 同 Claude Code).
const (
	monitorDefaultTimeout = 300000
	monitorMaxTimeout     = 3600000
)

type monitorInput struct {
	Command     string `json:"command" jsonschema:"The shell command or script to run. Its stdout is the event stream: each line becomes a notification, and exit ends the watch"`
	Description string `json:"description" jsonschema:"Short human-readable description of what you are monitoring (shown in notifications)."`
	TimeoutMS   int    `json:"timeout_ms,omitempty" jsonschema:"Kill the monitor after this deadline. Default 300000ms, max 3600000ms."`
}

func (monitorInput) RefineSchema(s *jsonschema.Schema) {
	t := s.Properties["timeout_ms"]
	t.Minimum, t.Maximum = jsonschema.Ptr(float64(1000)), jsonschema.Ptr(float64(monitorMaxTimeout))
	t.Default = json.RawMessage(strconv.Itoa(monitorDefaultTimeout))
}

func monitorDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: "Monitor",
		Description: "Start a background monitor that streams events from a long-running script. Each stdout line is an event: you keep working and notifications arrive before your next step; if you are idle, an event wakes you for a new round. " +
			"Events arrive on their own schedule and are not replies from the user.\n" +
			"Your script's stdout is the event stream. Each line becomes a notification. Exit ends the watch. Lines that arrive together are delivered as one event (at most 50 lines; at most 100 events per monitor); all output is also written to the output file.\n" +
			"Use it to wait for something to happen (a build or test finishes, an error appears in a log, a file shows up) instead of polling. " +
			"For a single notification when a condition becomes true, use Bash with run_in_background and a command that exits when it is true, e.g. `until grep -q \"Ready in\" dev.log; do sleep 0.5; done`.\n" +
			"Script quality: every pipe stage must flush per line (grep needs --line-buffered, awk needs fflush()); in poll loops, handle transient failures (curl ... || true); write a specific description, it appears in every notification. " +
			"Stop a monitor with TaskStop.",
		NoTimeout: true,
	}, func(ctx context.Context, env tool.Env, a monitorInput) tool.Result {
		e := env.(*sessionEnv)
		if strings.TrimSpace(a.Command) == "" {
			return tool.Errorf("command is empty")
		}
		timeout := cmp.Or(a.TimeoutMS, monitorDefaultTimeout)
		in := bashInput{Command: a.Command, Description: a.Description, RunInBackground: true, monitor: true}
		x, err := e.h.startExec(e, in, loop.ToolUseIDFrom(ctx))
		if err != nil {
			return tool.Errorf("%v", err)
		}
		defer close(x.settled)
		sh, err := x.toBackground(time.Duration(timeout) * time.Millisecond)
		if err != nil {
			x.abort(err)
			return tool.Errorf("Could not start the monitor: %v", err)
		}
		return tool.Text(fmt.Sprintf("Monitor started (task %s, timeout %dms). You will be notified on each event. Keep working — do not poll or sleep. "+
			"Events may arrive while you are waiting for the user — an event is not their reply.", shellTask(sh.ID), timeout))
	})
}

// pumpMonitor 定期检测 Monitor 新增整行并经 observeMonitor 推进送达偏移, 进程退出时执行末次检测.
// 末行无换行尾部由 finishShell 在结束事务内一并记录; monitorEvents 上限由 store.ObserveMonitor 强制.
func (h *Harness) pumpMonitor(x *shellExec, sh *session.Shell) {
	defer h.wg.Done()
	defer Guard("monitor")
	defer close(x.pumped)
	t := time.NewTicker(monitorEvery)
	defer t.Stop()
	var sent int64 // 已落库偏移, 无新整行时跳过写库
	for {
		final := false
		select {
		case <-x.exited:
			final = true
		case <-t.C:
		}
		if errors.Is(context.Cause(x.ctx), errShutdown) {
			return
		}
		if lineEnd, _ := x.out.lines(); lineEnd > sent && h.observeMonitor(sh, lineEnd) {
			sent = lineEnd
		}
		if final {
			return
		}
	}
}

// observeMonitor 将 Monitor 可送达字节偏移 upto 写入库并按需递增通知序号唤醒会话 (停止中会话跳过), 返回写库事务是否成功.
func (h *Harness) observeMonitor(sh *session.Shell, upto int64) bool {
	rung := false
	err := backoff.Do(background(), writeRetry, func(int) error {
		rung = false
		return h.st.InTx(background(), func(tx *store.Tx) error {
			owner, err := tx.Session(background(), sh.SessionID)
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			if err != nil || owner.Stopping() {
				return err
			}
			rung, err = tx.ObserveMonitor(background(), sh.ID, owner.ID, upto, monitorEvents)
			return err
		})
	})
	if err != nil {
		slog.Warn("Monitor: record new output and ring the session", "shell", sh.ID, "err", err)
		return false
	}
	if rung {
		h.wake(sh.SessionID)
	}
	return true
}
