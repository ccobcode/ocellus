package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"path/filepath"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/procenv"
)

// Capabilities 处理插件在单次调用期间回调的宿主能力 (按工具, hook, HTTP 或 Automator 作用域隔离).
type Capabilities interface {
	Call(ctx context.Context, name string, args json.RawMessage) (any, error)
}

// process 管理单个边车进程及其 JSON-RPC 通道: 经单槽 slot 串行调度宿主请求, readLoop 分发回包与 capability.call.
// 调用方 ctx 取消时先返回, 槽位由在途请求占用直至回包到达 (随后丢弃) 或进程退出.
type process struct {
	id      string
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	read    *bufio.Reader
	writeMu sync.Mutex
	slot    chan struct{}
	// 边车退出时关闭, 立即唤醒等待槽位的调用
	exited chan struct{}

	mu       sync.Mutex
	pending  map[string]chan rpcResponse
	current  *inflight
	seq      uint64
	closed   bool
	err      error
	exitedAt time.Time
	stopping bool // 宿主主动关闭标记, 用于区分预期退出与异常退出
	// drained 表示收口已持槽; drainTried 记录已尝试收口 (重装配前已收口时关闭阶段直接复用状态)
	drained    bool
	drainTried bool
}

// inflight 记录当前占槽调用; abandonedAt 为调用方提前放弃的时刻.
type inflight struct {
	id          string
	ctx         context.Context
	caps        Capabilities
	abandonedAt time.Time
}

// Launch 配置边车启动环境与宿主数据库连接串; 声明 migrations 的插件启动前由宿主迁移独立 schema 并注入 OCELLUS_PLUGIN_DATABASE_URL.
type Launch struct {
	Env         map[string]string
	DatabaseURL string
}

// startProcess 使用 procenv 白名单环境与独立进程组启动 Node.js 边车, 便于退出时整组回收.
func startProcess(_ context.Context, cfg Config, dir string, env map[string]string) (*process, error) {
	cmd := exec.Command("node", filepath.Join(dir, cfg.Entry))
	cmd.Dir = dir
	cmd.Env = procenv.Inherited(env)
	cmd.SysProcAttr = procenv.GroupAttr()
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start plugin %s: %w", cfg.ID, err)
	}
	p := &process{id: cfg.ID, cmd: cmd, stdin: stdin, read: bufio.NewReader(stdout), slot: make(chan struct{}, 1),
		exited: make(chan struct{}), pending: map[string]chan rpcResponse{}}
	logged := make(chan struct{})
	go func() { defer close(logged); p.logErrors(stderr) }()
	go func() {
		p.readLoop()
		<-logged // 读完两路输出后再 Wait, 避免提前关闭管道
		p.finish(p.cmd.Wait())
	}()
	return p, nil
}

const maxLogLine = 64 << 10

// logErrors 持续消费边车 stderr 防止管道写满阻塞, 单行截断至 maxLogLine 字节记日志.
func (p *process) logErrors(r io.Reader) {
	br := bufio.NewReaderSize(r, maxLogLine)
	for {
		line, more, err := br.ReadLine()
		if err != nil {
			return
		}
		if !more {
			slog.Info("plugin output", "plugin", p.id, "line", string(line))
			continue
		}
		slog.Info("plugin output (truncated)", "plugin", p.id, "line", string(line))
		for more && err == nil {
			_, more, err = br.ReadLine()
		}
	}
}

func (p *process) readLoop() {
	for {
		line, err := p.read.ReadBytes('\n')
		if err != nil {
			return
		}
		p.dispatch(line)
	}
}

// orphanLimit 是调用方放弃后, 在途调用继续回调宿主能力的超时上限.
const orphanLimit = 2 * time.Minute

// dispatch 分发边车输出行: capability.call 路由至当前在途调用, 回包唤醒等待方并在匹配在途请求时归还槽位.
func (p *process) dispatch(line []byte) {
	var msg rpcRequest
	if err := json.Unmarshal(line, &msg); err != nil {
		slog.Warn("plugin wrote a line that is not JSON, skipped", "plugin", p.id, "line", fmt.Sprintf("%.200s", line))
		return
	}
	if msg.Method == "capability.call" {
		p.capability(msg)
		return
	}
	var res rpcResponse
	if err := json.Unmarshal(line, &res); err != nil {
		slog.Warn("decode the plugin's reply, skipped", "plugin", p.id, "err", err)
		return
	}
	p.mu.Lock()
	waiter := p.pending[res.ID]
	delete(p.pending, res.ID)
	done := p.current != nil && p.current.id == res.ID
	if done {
		p.current = nil
	}
	p.mu.Unlock()
	if waiter != nil {
		waiter <- res // 有缓冲, 不阻塞
	}
	if done {
		<-p.slot
	}
}

// finish 在边车退出时记录退出错误, 唤醒全部等待方并释放槽位与 exited 通道.
func (p *process) finish(err error) {
	p.mu.Lock()
	p.err, p.exitedAt = err, time.Now()
	p.closed = true
	if p.stopping {
		slog.Info("plugin exited", "plugin", p.id, "err", err)
	} else {
		slog.Warn("plugin exited", "plugin", p.id, "err", err)
	}
	for id, ch := range p.pending {
		close(ch)
		delete(p.pending, id)
	}
	held := p.current != nil
	p.current = nil
	p.mu.Unlock()
	if held {
		<-p.slot
	}
	close(p.exited)
}

func (p *process) write(v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = p.stdin.Write(append(raw, '\n'))
	return err
}

// send 在后台协程写入单条消息, 避免边车阻塞读取时卡住调用方超时控制且保证帧完整.
func (p *process) send(v any) <-chan error {
	done := make(chan error, 1)
	go func() { done <- p.write(v) }()
	return done
}

// forget 清理发送失败的调用记录并归还槽位.
func (p *process) forget(id string) {
	p.mu.Lock()
	delete(p.pending, id)
	held := p.current != nil && p.current.id == id
	if held {
		p.current = nil
	}
	p.mu.Unlock()
	if held {
		<-p.slot
	}
}

func (p *process) nextID() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seq++
	return fmt.Sprintf("host-%d", p.seq)
}

// call 发送 JSON-RPC 请求并等待回包; 插件业务错返回 contrib.CallError, 通信或超时故障返回 contrib.NoAnswer.
func (p *process) call(ctx context.Context, method string, params any, caps Capabilities, out any) error {
	return p.callWith(ctx, method, func(context.Context) (any, error) { return params, nil }, caps, out)
}

type inProcessKey struct{}

// callWith 在取得槽位后再调 build 组装参数, 保证 automator.invoke 等快照反映前序写调用落库后的状态.
func (p *process) callWith(ctx context.Context, method string, build func(context.Context) (any, error), caps Capabilities, out any) error {
	if ctx.Value(inProcessKey{}) == p {
		return p.noAnswer(fmt.Errorf("re-entrant call %s while handling a capability for plugin %s", method, p.id))
	}
	select {
	case p.slot <- struct{}{}:
	case <-ctx.Done():
		return p.noAnswer(ctx.Err())
	case <-p.exited:
		return p.notRunning()
	}
	if err := ctx.Err(); err != nil {
		<-p.slot
		return p.noAnswer(err)
	}
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if closed {
		<-p.slot
		return p.notRunning()
	}
	params, err := build(ctx)
	if err != nil {
		<-p.slot
		return err
	}
	raw, err := json.Marshal(params)
	if err != nil {
		<-p.slot
		return fmt.Errorf("encode the params of %s: %w", method, err)
	}
	if err := ctx.Err(); err != nil {
		<-p.slot
		return p.noAnswer(err)
	}
	id := p.nextID()
	ch := make(chan rpcResponse, 1)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		<-p.slot
		return p.notRunning()
	}
	p.pending[id] = ch
	p.current = &inflight{id: id, ctx: ctx, caps: caps}
	p.mu.Unlock()
	sent := p.send(rpcRequest{ID: id, Method: method, Params: raw})
	for {
		select {
		case err := <-sent:
			if err != nil {
				p.forget(id)
				return p.noAnswer(err)
			}
			sent = nil
		case res, open := <-ch:
			if !open {
				return p.notRunning()
			}
			if res.Error != nil {
				return &contrib.CallError{Message: res.Error.Message, Code: res.Error.Code}
			}
			if out == nil || len(res.Result) == 0 || string(res.Result) == "null" {
				return nil
			}
			if err := json.Unmarshal(res.Result, out); err != nil {
				return p.noAnswer(fmt.Errorf("decode the answer to %s: %w", method, err))
			}
			return nil
		case <-ctx.Done():
			p.mu.Lock()
			delete(p.pending, id)
			if p.current != nil && p.current.id == id {
				p.current.abandonedAt = time.Now()
			}
			p.mu.Unlock()
			if sent != nil {
				// 写未完成时转后台等待, 写失败则归还槽位; 写成功则同在途请求等待回包
				go func() {
					if <-sent != nil {
						p.forget(id)
					}
				}()
			}
			return p.noAnswer(ctx.Err())
		}
	}
}

const (
	stateRunning = "running"
	stateExited  = "exited"
	stateStuck   = "stuck"
)

// stuckAfter 为调用方放弃后占槽多久判定为 stuck (测试可覆写).
var stuckAfter = orphanLimit

func (p *process) state() (state string, err error, since time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case p.closed:
		return stateExited, p.err, p.exitedAt
	case p.current != nil && !p.current.abandonedAt.IsZero() && time.Since(p.current.abandonedAt) > stuckAfter:
		return stateStuck, fmt.Errorf("a call to plugin %s is still unanswered after its caller gave up", p.id), p.current.abandonedAt
	}
	return stateRunning, nil, time.Time{}
}

func (p *process) noAnswer(cause error) error { return &contrib.NoAnswer{Plugin: p.id, Err: cause} }

func (p *process) notRunning() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.err != nil {
		return p.noAnswer(fmt.Errorf("the process is not running: %w", p.err))
	}
	return p.noAnswer(errors.New("the process is not running"))
}

// capability 按当前在途调用的作用域应答能力请求 (校验 parent 一致性); 调用方已取消时改用 orphanLimit 超时.
func (p *process) capability(req rpcRequest) {
	var params struct {
		Parent string `json:"parent"`
	}
	_ = json.Unmarshal(req.Params, &params)
	p.mu.Lock()
	cur := p.current
	p.mu.Unlock()
	switch {
	case cur == nil:
		slog.Warn("plugin called a capability with no host call in progress, refused", "plugin", p.id, "parent", params.Parent)
		_ = p.write(rpcResponse{ID: req.ID, Result: null, Error: &rpcError{Message: "no host call is in progress, so no host capabilities are available"}})
		return
	case params.Parent != "" && params.Parent != cur.id:
		slog.Warn("plugin capability call names a parent that is not the call in progress, refused", "plugin", p.id, "parent", params.Parent, "current", cur.id)
		_ = p.write(rpcResponse{ID: req.ID, Result: null, Error: &rpcError{Message: fmt.Sprintf("the parent call %s is not in progress", params.Parent)}})
		return
	}
	ctx := context.WithValue(cur.ctx, inProcessKey{}, p)
	if ctx.Err() != nil {
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), orphanLimit)
		defer cancel()
		ctx = c
	}
	p.answerCapability(ctx, req, cur.caps)
}

func (p *process) answerCapability(ctx context.Context, req rpcRequest, caps Capabilities) {
	var params struct {
		Capability string          `json:"capability"`
		Args       json.RawMessage `json:"args"`
	}
	var result any
	var rpcErr *rpcError
	if err := json.Unmarshal(req.Params, &params); err != nil {
		rpcErr = &rpcError{Message: err.Error()}
	} else if caps == nil {
		rpcErr = &rpcError{Message: "the current call has no host capabilities"}
	} else {
		result, err = caps.Call(ctx, params.Capability, params.Args)
		if err != nil {
			rpcErr = &rpcError{Message: err.Error()}
		}
	}
	raw, err := json.Marshal(result)
	if err != nil {
		raw, rpcErr = null, &rpcError{Message: "encode the capability result: " + err.Error()}
	}
	_ = p.write(rpcResponse{ID: req.ID, Result: raw, Error: rpcErr})
}

var null = json.RawMessage("null")

// drain 最多等待 wait 获取槽位以阻断后续请求; 已执行过收口时直接返回既有结果.
func (p *process) drain(wait time.Duration) bool {
	p.mu.Lock()
	if p.drainTried {
		drained := p.drained
		p.mu.Unlock()
		return drained
	}
	p.drainTried = true
	p.mu.Unlock()
	select {
	case p.slot <- struct{}{}:
	case <-p.exited:
		return true
	case <-time.After(wait):
		slog.Warn("plugin calls still in flight at shutdown, no longer waiting", "plugin", p.id, "waited", wait)
		return false
	}
	p.mu.Lock()
	p.drained = true
	p.mu.Unlock()
	return true
}

func (p *process) undrain() {
	p.mu.Lock()
	held := p.drained
	p.drained, p.drainTried = false, false
	p.mu.Unlock()
	if held {
		<-p.slot
	}
}

// drainWait 为关闭或重载换下旧进程时等待在途调用的上限 (测试可覆写).
var drainWait = 10 * time.Second

// close 先收口在途调用, 再发送 plugin.shutdown (不占槽), 关闭 stdin 并在 exitWait 后强制结束进程组.
func (p *process) close() {
	p.drain(drainWait)
	id := p.nextID()
	ch := make(chan rpcResponse, 1)
	p.mu.Lock()
	p.stopping = true
	closed := p.closed
	if !closed {
		p.pending[id] = ch
	}
	p.mu.Unlock()
	if !closed {
		sent := p.send(rpcRequest{ID: id, Method: "plugin.shutdown", Params: null})
		wait := time.After(shutdownWait)
		select {
		case err := <-sent:
			if err == nil {
				select {
				case <-ch:
				case <-p.exited:
				case <-wait:
				}
			}
		case <-p.exited:
		case <-wait:
		}
	}
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
	_ = p.stdin.Close()
	select {
	case <-p.exited:
	case <-time.After(exitWait):
		p.killGroup()
	}
	p.undrain()
}

// kill 跳过收口直接关闭 stdin 并结束进程组 (用于加载失败的边车).
func (p *process) kill() {
	p.mu.Lock()
	p.stopping = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	p.killGroup()
}

// killGroup 结束边车进程组并等待 exitWait; 已退出进程跳过以避免误杀复用 PID.
func (p *process) killGroup() {
	select {
	case <-p.exited:
		return
	default:
	}
	procenv.KillGroup(p.cmd.Process.Pid)
	select {
	case <-p.exited:
	case <-time.After(exitWait):
	}
}

const (
	shutdownWait = 2 * time.Second
	exitWait     = 500 * time.Millisecond
)
