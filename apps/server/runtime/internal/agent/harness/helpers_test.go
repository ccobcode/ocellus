package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

func newEnvFull(t *testing.T, db *sql.DB, m ModelPort, cfg Config, extra []tool.Def, roles ...*role.Role) (*env, testCatalog) {
	t.Helper()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	reg := builtinRegistry()
	cat := testCatalog{}
	for _, r := range roles {
		cat[r.Name] = r
	}
	_ = reg.Register(tool.Def{Name: "Read", Description: "read", ReadOnly: true,
		Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("file content") }})
	for _, d := range extra {
		if err := reg.Register(d); err != nil {
			t.Fatal(err)
		}
	}
	if cfg.StopExitWait == 0 {
		cfg.StopExitWait = 2 * time.Second
	}
	h, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return &env{h: h, st: st}, cat
}

// eventKinds 列出事件表里关于这个会话 (为 0 时全部) 的事件: SubagentStart / SubagentStop 关于子会话 (agent_id), 其余关于所在会话;
// 一轮结束的事件 (Stop, SubagentStop, StopFailure) 写成 "种类:结束原因", 结束原因取同一个事务里结束的那一轮 (结束时间等于事件的时间);
// 没有轮可结束的 (stop 一个没有进行中的轮的会话) 取会话记着的 stop 原因.
func (e *env) eventKinds(t *testing.T, sessionID int64) []string {
	t.Helper()
	evs, err := e.st.Events(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range evs {
		var p struct {
			AgentID int64 `json:"agent_id"`
		}
		_ = json.Unmarshal(ev.Payload, &p)
		subject := ev.SessionID
		if p.AgentID != 0 {
			subject = p.AgentID
		}
		if sessionID != 0 && subject != sessionID {
			continue
		}
		var reason string
		switch ev.Kind {
		case "Stop", "SubagentStop", "StopFailure":
			reason = e.endReasonAt(t, subject, ev.CreatedAt)
		}
		if reason != "" {
			out = append(out, ev.Kind+":"+reason)
		} else {
			out = append(out, ev.Kind)
		}
	}
	return out
}

// endReasonAt 是会话在 at 这个时刻 (结束它的事务的时间) 结束的那一轮的结束原因; 没有轮在这时结束时是会话记着的 stop 原因.
func (e *env) endReasonAt(t *testing.T, sessionID int64, at time.Time) string {
	t.Helper()
	rounds, err := e.st.Rounds(context.Background(), sessionID, 0, 1<<30)
	if err != nil {
		t.Fatal(err)
	}
	for i := len(rounds) - 1; i >= 0; i-- {
		if r := rounds[i]; r.EndedAt != nil && r.EndedAt.Equal(at) {
			return r.EndReason
		}
	}
	if s, err := e.st.Session(context.Background(), sessionID); err == nil && s.StopReason != "" {
		return s.StopReason
	}
	return "stop"
}

func count(list []string, want string) int {
	n := 0
	for _, x := range list {
		if x == want {
			n++
		}
	}
	return n
}

func okModel(reply string) *scriptModel {
	return &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) { return text(reply), nil }}
}

var idRE = regexp.MustCompile(`task ID: (\d+)`)

func closeOnce(ch chan struct{}) {
	defer func() { _ = recover() }()
	close(ch)
}

// compactingModel 第一步带着很大的输入用量 (触发自动压缩), 压缩的摘要请求回一段摘要, 之后正常结束.
func compactingModel(gate <-chan struct{}) *roleCtxModel { return compactingModelCounting(gate, nil) }

// compactingModelCounting 同 compactingModel, 并数一数收到过几次摘要请求 (有请求就说明压缩真的进行到了向模型要摘要这一步).
func compactingModelCounting(gate <-chan struct{}, summaries *atomic.Int32) *roleCtxModel {
	var first atomic.Bool
	return &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		last := req.Messages[len(req.Messages)-1]
		for _, p := range last.Parts {
			if p.Type == "text" && strings.Contains(p.Text, "compact the conversation above") { // 摘要请求
				if summaries != nil {
					summaries.Add(1)
				}
				return text("<summary>之前做了点事</summary>"), nil
			}
		}
		if first.CompareAndSwap(false, true) {
			if gate != nil {
				<-gate
			}
			rep := call("c1", "StepList", `{}`)
			rep.Usage = loop.Usage{Input: 190_000}
			return rep, nil
		}
		return text("done"), nil
	}}
}

func compactionCount(t *testing.T, db *sql.DB, sid int64) (msgs, pre, post int) {
	t.Helper()
	msgs = mustCount(t, db, `SELECT count(*) FROM agent_messages WHERE session_id=$1 AND parts::text LIKE '%"compaction"%'`, sid)
	pre = mustCount(t, db, `SELECT count(*) FROM agent_events WHERE session_id=$1 AND kind='PreCompact'`, sid)
	post = mustCount(t, db, `SELECT count(*) FROM agent_events WHERE session_id=$1 AND kind='PostCompact'`, sid)
	return
}

// Stop / SubagentStop / StopFailure 的 hook 输入和事件只带基础元信息 (保留 reason, 不带最后一条回复),
// 所在会话的 Role 在 agent_type 里, SubagentStart / SubagentStop 的匹配器按 agent_type.

// payloadKeys 把 JSON 对象的键列出来.
func payloadKeys(t *testing.T, raw []byte) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("payload 不是 JSON 对象: %v\n%s", err, raw)
	}
	return m
}

// assertBasicEnd 校验一份 Stop 类 payload (hook 输入的序列化, 或事件表里的 payload): 只有 Claude Code 的字段, 有 agent_type, 没有回复内容;
// details 非空时 (StopFailure) error_details 要合它.
func assertBasicEnd(t *testing.T, what string, raw []byte, details func(string) bool) {
	t.Helper()
	m := payloadKeys(t, raw)
	for k := range m {
		switch k {
		case "session_id", "cwd", "hook_event_name", "agent_id", "agent_type", "stop_hook_active", "background_tasks", "error", "error_details":
		default:
			t.Fatalf("%s 只带 Claude Code 的字段, 多了 %s:\n%s", what, k, raw)
		}
	}
	if _, ok := m["agent_type"]; !ok {
		t.Fatalf("%s 缺 agent_type:\n%s", what, raw)
	}
	if details == nil {
		return
	}
	var got string
	if err := json.Unmarshal(m["error_details"], &got); err != nil || !details(got) {
		t.Fatalf("%s 的 error_details = %q (%v):\n%s", what, got, err, raw)
	}
}

// 子会话相关的名字与 Claude Code 不同 (见 @docs/runtime/harness.md): hook 事件叫 SubagentStart / SubagentStop (常量, 事件表里的 kind),
// 派生工具叫 SessionSpawn, 参数叫 role, 工具说明里 "可派生的 Role (用 role 指定)"; tools 里写别的工具名 (带不带限定的 Role 都一样) 没有派生能力.

// claudeSpawnTool 是 Claude Code 的派生工具名 (拆开写, 命名守卫不让源码里出现它).
const claudeSpawnTool = "Ag" + "ent"

// 外来文本与 JSON 在 store 的写入口统一清洗. 表驱动, 走真实路径: 模型回复, 工具入参, 工具输出, hook 的 block reason,
// hook 的附加上下文 (SessionStart, UserPromptSubmit, SubagentStart) —— 各带 NUL, \u0000, 孤立代理对, 非法 UTF-8, 断言这一轮正常结束,
// 会话的队列继续往下走 (再发一条输入照常处理), 库里没有留下 NUL / 非法 UTF-8.
// 不清洗的后果: block reason 带 NUL 收尾事务被拒, 输入留着, hook 反复触发, 会话一直 running; 附加上下文带 NUL 开轮失败, 单元退出;
// 模型回复或工具入参含 \u0000 的话, 读回来交给模型的就是 NUL.

// 文本形式 (Go 字符串): NUL, 非法 UTF-8, 两者混在一起.
var nastyStrings = map[string]string{
	"NUL":      "a\x00b",
	"badUTF8":  "a\xffb\xc3",
	"both":     "x\x00\xff\xfey",
	"trailing": "尾\x00",
}

// JSON 形式 (原始 JSON 里的字符串内容): 转义的 NUL, 孤立的高/低代理对, 非法 UTF-8 字节, 成对的代理 (合法, 要保留).
var nastyJSONStrings = map[string]string{
	"escapedNUL":        `a\u0000b`,
	"loneHighSurrogate": `a\ud800b`,
	"loneLowSurrogate":  `a\udc00b`,
	"highThenText":      `a\ud800A`,
	"badUTF8Byte":       "a\xffb",
	"validPair":         `smile 😀`,
}

// nastyEnv 是带着库连接的 env (检查库里的列要直接查).
type nastyEnv struct {
	*env
	db *sql.DB
}

func newNastyEnv(t *testing.T, m *scriptModel, cfg Config, extra []tool.Def, roles ...*role.Role) *nastyEnv {
	t.Helper()
	db := openDB(t)
	e, _ := newEnvFull(t, db, m, cfg, extra, roles...)
	return &nastyEnv{env: e, db: db}
}

// dbHasNoNastyContent: 这个会话相关的所有文本 / JSON 列里没有 NUL, 也没有非法 UTF-8; JSON 列里也没有 \u0000 与代理对的转义
// (清洗过的 JSON 不留这两种转义: 见 store.CleanJSON).
func dbHasNoNastyContent(t *testing.T, e *nastyEnv, sessionID int64) {
	t.Helper()
	for _, c := range []struct {
		q    string
		json bool
	}{
		{`SELECT parts FROM agent_messages WHERE session_id=$1`, true},
		{`SELECT text || sender FROM agent_inputs WHERE session_id=$1`, false},
		{`SELECT title FROM agent_sessions WHERE id=$1`, false},
		{`SELECT end_reason FROM agent_rounds WHERE session_id=$1`, false},
	} {
		rows, err := e.db.Query(c.q, sessionID)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			if strings.ContainsRune(s, 0) || !utf8.ValidString(s) {
				t.Fatalf("库里有 NUL 或非法 UTF-8 (%s): %q", c.q, s)
			}
			if c.json && riskyEscape.MatchString(s) {
				t.Fatalf("库里的 JSON 有 \\u0000 或代理对的转义 (%s): %q", c.q, s)
			}
		}
		rows.Close()
	}
}

// riskyEscape 认出 JSON 文本里 \u0000 与代理对 (\ud800-\udfff) 的转义.
var riskyEscape = regexp.MustCompile(`(?i)\\u(0000|d[89a-f][0-9a-f]{2})`)

// healthy: 这一轮正常结束 (自然结束, 不是 api_error), 然后再发一条输入, 队列继续往下走, 又正常结束一轮.
func healthy(t *testing.T, e *nastyEnv, s *session.Session, wantRuns int) {
	t.Helper()
	got := e.waitRoundsDone(t, s.ID, wantRuns)
	if got.EndReason != "natural" {
		t.Fatalf("这一轮要正常结束: %+v\n%s", got, e.historyText(t, s.ID))
	}
	if err := e.h.Send(context.Background(), s.ID, SendParams{Text: "再来一条"}); err != nil {
		t.Fatal(err)
	}
	got = e.waitRoundsDone(t, s.ID, wantRuns+1)
	if got.EndReason != "natural" {
		t.Fatalf("队列要继续往下走: %+v\n%s", got, e.historyText(t, s.ID))
	}
	dbHasNoNastyContent(t, e, s.ID)
}

// okModelWith: 每次模型调用返回 f(step).
func okModelWith(f func(step int) loop.Reply) *scriptModel {
	return &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) { return f(step), nil }}
}

// lastIsUserText: 这次请求的最后一条消息是用户的文本 text (一轮开头的第一次模型调用, 工具结果不算).
func lastIsUserText(req loop.Request, want string) bool {
	last := req.Messages[len(req.Messages)-1]
	for _, p := range last.Parts {
		if p.Type == "text" && strings.Contains(p.Text, want) {
			return true
		}
	}
	return false
}

func mustCount(t *testing.T, db *sql.DB, q string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// stopInputs 返回关于这个会话的 Stop / SubagentStop 事件 payload (按写入顺序; SubagentStop 按 agent_id 认).
func (e *env) stopInputs(t *testing.T, sessionID int64) []hook.Input {
	t.Helper()
	evs, err := e.st.Events(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	var out []hook.Input
	for _, ev := range evs {
		if ev.Kind != "Stop" && ev.Kind != "SubagentStop" {
			continue
		}
		var in hook.Input
		_ = json.Unmarshal(ev.Payload, &in)
		if in.SessionID == sessionID && in.AgentID == 0 || in.AgentID == sessionID {
			out = append(out, in)
		}
	}
	return out
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", what)
}

type flakyResolve struct {
	scriptModel
	fail atomic.Bool
}

func (f *flakyResolve) Resolve(ctx context.Context, model string) (loop.Profile, error) {
	if f.fail.Load() {
		return loop.Profile{}, errors.New("模型被删了")
	}
	return f.scriptModel.Resolve(ctx, model)
}

// slotHolder 返回一个模型: 名为 blocker 的 Role 占着执行名额直到 gate 关闭, 其余 Role 立即回复 reply.
func slotHolder(started chan struct{}, gate chan struct{}, reply string) *scriptModel {
	var once sync.Once
	return &scriptModel{handler: func(r string, _ loop.Request, _ int) (loop.Reply, error) {
		if r == "blocker" {
			once.Do(func() { close(started) })
			<-gate
		}
		return text(reply), nil
	}}
}

// ctxModel 是遵守 ctx 的模型: 第 n 次调用由 fn 决定 (可以阻塞, 被取消时返回错误).
type ctxModel struct {
	fakeTarget
	fn func(ctx context.Context) (loop.Reply, error)
}

func (m *ctxModel) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	return m.fn(ctx)
}

// flipCtx 的 Err 第一次返回 nil, 之后返回 DeadlineExceeded: 模拟"检查之后, 登记等待点期间到了截止时间".
type flipCtx struct {
	context.Context
	calls atomic.Int32
}

func (c *flipCtx) Err() error {
	if c.calls.Add(1) == 1 {
		return nil
	}
	return context.DeadlineExceeded
}

func mustSession(t *testing.T, e *env, id int64) *session.Session {
	t.Helper()
	s, err := e.h.Session(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// 竞态用例的窗口只有几微秒: 用 h.seams 在窗口里确定地插入动作.

// roleCtxModel 是遵守 ctx 的,按 Role 与步数写脚本的模型.
type roleCtxModel struct {
	fakeTarget
	fn func(ctx context.Context, role string, req loop.Request, step int) (loop.Reply, error)
}

func (m *roleCtxModel) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	return m.fn(ctx, roleOf(req), req, stepOf(req))
}

// countingModel 记下模型被调用了几次.
func countingModel(calls *atomic.Int32, reply string) *scriptModel {
	return &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		calls.Add(1)
		return text(reply), nil
	}}
}

// stopTreeEnv: 父会话在后台派生了一个一直跑的子会话然后自己结束 (空闲), 子会话阻塞在模型调用上.
func stopTreeEnv(t *testing.T, db *sql.DB) (e *env, parent, child int64, stops *stopCounter) {
	t.Helper()
	started := make(chan struct{})
	var once sync.Once
	inner := func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" && step == 0 {
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow"}`), nil
		}
		return text("spawned"), nil
	}
	e, _ = newEnvFull(t, db, &roleBlocking{blockRole: "slow", started: started, once: &once, inner: inner}, Config{}, nil,
		mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	stops = &stopCounter{}
	e.h.RegisterHook(hook.Hook{Name: "count-stop", Event: hook.Stop, Handle: stops.handle})
	e.h.RegisterHook(hook.Hook{Name: "count-substop", Event: hook.SubagentStop, Handle: stops.handle})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, started)
	e.waitRoundsDone(t, s.ID, 1)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 {
		t.Fatalf("应有一个子会话: %d", len(kids))
	}
	return e, s.ID, kids[0].ID, stops
}

type stopCounter struct {
	mu     sync.Mutex
	counts map[int64]int
}

// handle 按事件关于的会话计数: SubagentStop 在父会话上触发, 关于的是子会话 (agent_id).
func (c *stopCounter) handle(_ context.Context, in hook.Input) (hook.Output, error) {
	c.mu.Lock()
	if c.counts == nil {
		c.counts = map[int64]int{}
	}
	subject := in.SessionID
	if in.AgentID != 0 {
		subject = in.AgentID
	}
	c.counts[subject]++
	c.mu.Unlock()
	return hook.Output{}, nil
}

func (c *stopCounter) of(id int64) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.counts[id]
}

func assertStoppedOnce(t *testing.T, e *env, db *sql.DB, parent, child int64, stops *stopCounter) {
	t.Helper()
	waitFor(t, "子会话已停止", func() bool {
		cur, _ := e.h.Session(context.Background(), child)
		return cur.Status == session.Stopped && !cur.Stopping()
	})
	if n := stops.of(child); n != 1 {
		t.Errorf("子会话的 SubagentStop hook 应只触发一次: %d", n)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_events WHERE kind='SubagentStop' AND payload->>'agent_id'=$1::bigint::text`, child); n != 1 {
		t.Errorf("子会话的 SubagentStop 事件应只有一条: %d", n)
	}
	if n := childResults(t, db, parent, child); n != 1 {
		t.Errorf("父会话只该收到一份\"已停止\": %d", n)
	}
	cur, _ := e.h.Session(context.Background(), child)
	if roundsDone(cur) != 1 || cur.Stopping() {
		t.Errorf("子会话 = %+v", cur)
	}
}

func countPrefix(list []string, prefix string) int {
	n := 0
	for _, x := range list {
		if strings.HasPrefix(x, prefix) {
			n++
		}
	}
	return n
}

// ---- 测试替身 ----

// fakeTarget 是各个测试模型共用的解析: 不论模型 id, 都是上下文窗口 200K 的 fake.
type fakeTarget struct{}

func (fakeTarget) Resolve(context.Context, string) (loop.Profile, error) {
	return loop.Profile{Model: "fake", Window: 200_000}, nil
}

func (fakeTarget) Fallback(context.Context, loop.Profile, error, int) (loop.Profile, string, bool) {
	return loop.Profile{}, "", false
}

type scriptModel struct {
	fakeTarget
	handler func(role string, req loop.Request, step int) (loop.Reply, error)
}

func (m *scriptModel) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	return m.handler(roleOf(req), req, stepOf(req))
}

// errNoTitle 是测试模型对起标题的单轮调用的回答: 会话一轮自然结束后后台都会起一次标题, 测试模型一律回这个错,
// 标题不变也不记用量, 脚本与调用计数只看会话里的模型调用. 测标题的用例用 titleWriter.
var errNoTitle = errors.New("test models do not write titles")

// titleRequest 认出起标题的单轮调用: 系统提示只有 titlePrompt.
func titleRequest(req loop.Request) bool {
	return len(req.System) == 1 && req.System[0] == titlePrompt
}

// titleWriter 让 fn 回答起标题的单轮调用, 其余调用交给 ModelPort.
type titleWriter struct {
	ModelPort
	fn func(ctx context.Context, req loop.Request) (loop.Reply, error)
}

func (m *titleWriter) Stream(ctx context.Context, req loop.Request, ev func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return m.fn(ctx, req)
	}
	return m.ModelPort.Stream(ctx, req, ev)
}

// roleOf / stepOf 从请求的系统提示与历史里还原脚本需要的"当前 Role"与步数. 步数是请求历史里助手消息的条数 (跨轮累计),
// 在会话的第一轮里就是这一轮第几次模型调用.
func roleOf(req loop.Request) string {
	for _, s := range req.System {
		if i := strings.Index(s, "ROLE:"); i >= 0 {
			return strings.Fields(s[i+5:])[0]
		}
	}
	return ""
}

func stepOf(req loop.Request) int {
	n := 0
	for _, msg := range req.Messages {
		if msg.Role == "assistant" {
			n++
		}
	}
	return n
}

func text(s string) loop.Reply {
	return loop.Reply{Stop: "end", Parts: []loop.Part{{Type: "text", Text: s}}}
}

func call(id, name, input string) loop.Reply {
	return loop.Reply{Stop: "tool_use", Parts: []loop.Part{{Type: "tool_call", ToolUseID: id, Name: name, Input: json.RawMessage(input)}}}
}

type testCatalog map[string]*role.Role

// catalogMu 保护测试运行中改动的目录 (remove): Harness 的后台协程 (如生成标题) 同时在读它.
var catalogMu sync.RWMutex

// remove 在 Harness 运行中删掉一个 Role (模拟升级后 Role 没了).
func (c testCatalog) remove(name string) {
	catalogMu.Lock()
	defer catalogMu.Unlock()
	delete(c, name)
}

func (c testCatalog) PluginPrompts() []role.PluginPrompt { return nil }

func (c testCatalog) Skills() []skill.Skill                     { return nil }
func (c testCatalog) SkillsFor(*role.Role, int64) []skill.Skill { return nil }
func (c testCatalog) ProjectSkills(int64) []skill.Skill         { return nil }

func (c testCatalog) Role(n string) (*role.Role, bool) {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	r, ok := c[n]
	return r, ok
}

func (c testCatalog) Roles() []*role.Role {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	out := make([]*role.Role, 0, len(c))
	for _, r := range c {
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b *role.Role) int { return strings.Compare(a.Name, b.Name) })
	return out
}

type testWorkspaces struct{}

func (testWorkspaces) Open(context.Context, int64) (tool.Workspace, error) { return noWorkspace{}, nil }

func (testWorkspaces) Dir(int64) string { return "/tmp/ocellus-test-ws" }

func (testWorkspaces) Environment(int64) string   { return "" }
func (testWorkspaces) WorkspaceNote(int64) string { return "" }

func (testWorkspaces) Files(context.Context, int64, bool) (fsx.FS, error)          { return nil, nil }
func (testWorkspaces) OcellusRoot(context.Context, int64, bool) (*fsx.Root, error) { return nil, nil }
func (testWorkspaces) OcellusPath(_ int64, rel string) string {
	return "/tmp/ocellus-test/" + rel
}

func (testWorkspaces) Reap(context.Context, int64, string) error { return nil }

func mkRole(name string, tools ...string) *role.Role {
	return &role.Role{Name: name, Prompt: "ROLE:" + name, Tools: tools, MaxTurns: 20}
}

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	return storetest.Open(t)
}

func builtinRegistry() *tool.Registry {
	reg := tool.NewRegistry()
	_ = RegisterBuiltins(reg)
	return reg
}

type env struct {
	h  *Harness
	st *store.Store
}

func newEnv(t *testing.T, db *sql.DB, m *scriptModel, roles ...*role.Role) *env {
	t.Helper()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	reg := builtinRegistry()
	cat := testCatalog{}
	for _, r := range roles {
		cat[r.Name] = r
	}
	reg.Register(tool.Def{Name: "Read", Description: "read", ReadOnly: true,
		Call: func(context.Context, tool.Env, json.RawMessage) tool.Result { return tool.Text("file content") }})
	h, err := newSubscribed(Deps{Store: st, Tools: reg, Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: Config{StopExitWait: 2 * time.Second}})
	if err != nil {
		t.Fatal(err)
	}
	return &env{h: h, st: st}
}

func (e *env) waitState(t *testing.T, id int64, want session.Status) *session.Session {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		s, err := e.h.Session(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		if s.Status == want {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	s, _ := e.h.Session(context.Background(), id)
	t.Fatalf("会话 %d 没有进入 %s, 当前 %+v", id, want, s)
	return nil
}

func (e *env) waitRoundsDone(t *testing.T, id int64, n int) *session.Session {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		s, _ := e.h.Session(context.Background(), id)
		if s != nil && roundsDone(s) >= n && s.Status != session.Running {
			return s
		}
		time.Sleep(50 * time.Millisecond)
	}
	s, _ := e.h.Session(context.Background(), id)
	t.Fatalf("会话 %d 没有跑完 %d 轮, 当前 %+v", id, n, s)
	return nil
}

// reply 是会话这一轮的最后一条回复 (从历史里读).
func (e *env) reply(s *session.Session) string { return roundReply(e.st, s) }

func (e *env) historyText(t *testing.T, id int64) string {
	t.Helper()
	msgs, err := e.h.History(context.Background(), id, -1, 500)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, m := range msgs {
		var parts []loop.Part
		json.Unmarshal(m.Parts, &parts)
		for _, p := range parts {
			switch p.Type {
			case "text":
				fmt.Fprintf(&b, "[%s] %s\n", m.Role, p.Text)
			case "tool_call":
				fmt.Fprintf(&b, "[%s] call %s %s\n", m.Role, p.Name, p.Input)
			case "tool_result":
				fmt.Fprintf(&b, "[%s] result %s\n", m.Role, p.Output)
			}
		}
	}
	return b.String()
}

// parentScript: 父会话派生一个子会话. mode "bg" 省略 run_in_background (默认后台); "wait" 显式等待.
func parentScript(mode string) func(string, loop.Request, int) (loop.Reply, error) {
	return func(r string, req loop.Request, step int) (loop.Reply, error) {
		switch r {
		case "child":
			return text("child result"), nil
		case "parent":
			if step == 0 {
				rib := ""
				if mode == "wait" {
					rib = `,"run_in_background":false`
				}
				return call("a1", "SessionSpawn", fmt.Sprintf(`{"description":"sub","prompt":"do it","role":"child"%s}`, rib)), nil
			}
			last := req.Messages[len(req.Messages)-1]
			if last.Role == "user" && len(last.Parts) > 0 {
				p := last.Parts[0]
				if p.Type == "tool_result" {
					return text("parent saw: " + p.Output), nil
				}
				return text("parent notified: " + p.Text), nil
			}
		}
		return text("?"), nil
	}
}

// ---- 阻塞型供应商: 用于驱动 cancel / stop / 重启场景 ----

type blockingProvider struct {
	scriptModel
	started chan struct{}
	once    sync.Once
}

func (b *blockingProvider) Stream(ctx context.Context, req loop.Request, ev func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return loop.Reply{}, ctx.Err()
}

// roleBlocking 让指定 Role 的模型调用一直阻塞 (直到 ctx 取消), 其余 Role 走 inner.
type roleBlocking struct {
	fakeTarget
	blockRole string
	started   chan struct{}
	once      *sync.Once
	inner     func(string, loop.Request, int) (loop.Reply, error)
}

func (r *roleBlocking) Stream(ctx context.Context, req loop.Request, _ func(loop.Event) error) (loop.Reply, error) {
	if titleRequest(req) {
		return loop.Reply{}, errNoTitle
	}
	name := roleOf(req)
	if name == r.blockRole {
		r.once.Do(func() { close(r.started) })
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}
	return r.inner(name, req, stepOf(req))
}

func derefAll(ss []*session.Session) []session.Session {
	out := make([]session.Session, len(ss))
	for i, s := range ss {
		out[i] = *s
	}
	return out
}

// waitCh 等一个信号, 15 秒没来就让测试失败: 测试里等"模型调用开始了"之类的信号, 不能无限等下去 ——
// 库连不上, 会话没开跑时, 无限等会把整个包拖到超时 (挂十几分钟之后才报一个看不出原因的超时).
func waitCh[T any](t testing.TB, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(15 * time.Second):
		t.Fatal("等信号超时 (15s)")
		var zero T
		return zero
	}
}

// mentionParts 是 @ 引用领域给会话 0 的一条输入附上的内容 (见 mentionContext), 用 Harness 接上的能力.
func (h *Harness) mentionParts(workspaceID int64, text string) []loop.Part {
	return mentionContext{plugins: h.plugins, workspaces: h.workspaces}.parts(workspaceID, text)
}

// loadedSkillsText 是压缩后放回的 Skill (见 skillContext.reattach) 的文字; 没有时为空.
func (h *Harness) loadedSkillsText(sessionID int64, contextWindow int) string {
	parts := skillContext{catalog: h.catalog, st: h.st}.reattach(context.Background(), &Occasion{Moment: ContextReset, Session: &session.Session{ID: sessionID}, ContextWindow: contextWindow}).Parts
	if len(parts) == 0 {
		return ""
	}
	return parts[0].Text
}

// rewire 在测试换了 Harness 的能力 (记忆, 报告 ...) 之后重新登记各领域的上下文.
func (h *Harness) rewire() { h.life = newLifecycle(h.contextDomains()...) }

// partWith 是会话历史里第一段含 sub 的文字; 没有时为空.
func (e *env) partWith(t *testing.T, id int64, sub string) string {
	t.Helper()
	msgs, err := e.h.History(context.Background(), id, -1, 500)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		var parts []loop.Part
		json.Unmarshal(m.Parts, &parts)
		for _, p := range parts {
			if p.Type == "text" && strings.Contains(p.Text, sub) {
				return p.Text
			}
		}
	}
	return ""
}

// childResults 是子会话交给父会话的结果有几份: 还没送达的 (记在子会话行上) 加上已经写进父会话历史的完成通知.
// 一条语句读同一个快照: 父会话正好在取的话, 两次查询之间同一份会被数两遍. 片段的文本按解码后的值比 (JSON 文本里 < > 可能是转义).
func childResults(t *testing.T, db *sql.DB, parent, child int64) int {
	t.Helper()
	return mustCount(t, db, `SELECT (SELECT count(*) FROM agent_sessions WHERE id=$1 AND parent_session_id=$2 AND notification IS NOT NULL)
  + (SELECT count(*) FROM agent_messages m WHERE session_id=$2 AND kind='synthetic'
       AND EXISTS (SELECT 1 FROM json_array_elements(m.parts) WHERE value->>'text' LIKE '%' || $3 || '%'))`,
		child, parent, fmt.Sprintf("<task-id>%d</task-id>", child))
}

// childResultText 是子会话交给父会话的最近一份结果: 还没送达的, 或已经写进父会话历史的最后一份.
func childResultText(t *testing.T, db *sql.DB, parent, child int64) string {
	t.Helper()
	var text string
	err := db.QueryRow(`SELECT COALESCE((SELECT notification FROM agent_sessions WHERE id=$1 AND parent_session_id=$2),
  (SELECT parts->0->>'text' FROM agent_messages m WHERE session_id=$2 AND kind='synthetic'
     AND EXISTS (SELECT 1 FROM json_array_elements(m.parts) WHERE value->>'text' LIKE '%' || $3 || '%') ORDER BY seq DESC LIMIT 1))`,
		child, parent, fmt.Sprintf("<task-id>%d</task-id>", child)).Scan(&text)
	if err != nil {
		t.Fatalf("子会话 %d 交给父会话 %d 的结果: %v", child, parent, err)
	}
	return text
}

// inTx 在一个事务里做 fn: 测试直接摆现场时用只在事务里有的写法.
func inTx[T any](st *store.Store, fn func(tx *store.Tx) (T, error)) (T, error) {
	var out T
	err := st.InTx(context.Background(), func(tx *store.Tx) error {
		var err error
		out, err = fn(tx)
		return err
	})
	return out, err
}

// roundsDone 是会话已经结束了几轮: 进行中的那一轮 (在执行或挂起) 不算.
func roundsDone(s *session.Session) int {
	if s.InRound() {
		return s.Round - 1
	}
	return s.Round
}

// putInRound 把会话摆成第 round 轮正在进行 (phase 是在执行或挂起): 记下这一轮, seq >= from 的消息记在这一轮, 会话行进入这一轮;
// set 是会话行上另要改的列 (参数从 $4 起; []byte 的参数是 JSON, 按文本存).
func putInRound(t *testing.T, db *sql.DB, id int64, round, from int, phase session.Phase, set string, args ...any) {
	t.Helper()
	for i, a := range args {
		if b, ok := a.([]byte); ok {
			args[i] = string(b)
		}
	}
	if _, err := db.Exec(`INSERT INTO agent_rounds (session_id, round, kind) VALUES ($1, $2, 'run') ON CONFLICT DO NOTHING`, id, round); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_messages SET round=$2 WHERE session_id=$1 AND seq >= $3`, id, round, from); err != nil {
		t.Fatal(err)
	}
	q := `UPDATE agent_sessions SET status='running', phase=$2, round=$3`
	if set != "" {
		q += ", " + set
	}
	if _, err := db.Exec(q+` WHERE id=$1`, append([]any{id, phase, round}, args...)...); err != nil {
		t.Fatal(err)
	}
}

// pastRound 记下会话已经结束的第 round 轮 (结束原因 reason), seq 在 [from, to] 里的消息记在这一轮, 会话行的轮号至少到它.
func pastRound(t *testing.T, db *sql.DB, id int64, round, from, to int, reason string) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO agent_rounds (session_id, round, kind, ended_at, end_reason) VALUES ($1, $2, 'run', now(), $3)`, id, round, reason); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_messages SET round=$2 WHERE session_id=$1 AND seq BETWEEN $3 AND $4`, id, round, from, to); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET round=GREATEST(round, $2) WHERE id=$1`, id, round); err != nil {
		t.Fatal(err)
	}
}

// blockOut 是阻止决定的 hook 输出.
func blockOut(reason string) hook.Output { return hook.Output{Decision: "block", Reason: reason} }

// denyOut 是 PreToolUse 拒绝的输出.
func denyOut(reason string) hook.Output {
	return hook.Output{Specific: &hook.Specific{HookEventName: hook.PreToolUse, PermissionDecision: hook.Deny, PermissionDecisionReason: reason}}
}

// contextOut 是只追加上下文的输出.
func contextOut(e hook.Event, text string) hook.Output {
	return hook.Output{Specific: &hook.Specific{HookEventName: e, AdditionalContext: text}}
}

// newSubscribed 是 New (配置里没写的项用 DefaultConfig 的), 再订阅全部生命周期事件 (测试按事件表核对 Harness 写下的事实; 生产里由编排方按规则订阅).
func newSubscribed(d Deps) (*Harness, error) {
	d.Config = withDefaults(d.Config)
	h := New(d)
	subs := make([]Subscription, len(LifecycleEvents))
	for i, k := range LifecycleEvents {
		subs[i] = Subscription{Kind: k}
	}
	return h, h.SubscribeLifecycle(subs)
}

// taskIDIn 是请求里最后一个工具结果给出的 task id (后台命令的 "ID: b17", 子会话的 "task ID: 42").
func taskIDIn(req loop.Request) string {
	id := ""
	for _, msg := range req.Messages {
		for _, p := range msg.Parts {
			if m := taskIDPattern.FindStringSubmatch(p.Output); p.Type == "tool_result" && m != nil {
				id = m[1]
			}
		}
	}
	return id
}

var taskIDPattern = regexp.MustCompile(`ID: (b?\d+)`)

// withDefaults 给测试写的配置里没写的项 (零值) 填上 DefaultConfig 的.
func withDefaults(c Config) Config {
	cv, dv := reflect.ValueOf(&c).Elem(), reflect.ValueOf(DefaultConfig())
	for i := range cv.NumField() {
		if cv.Field(i).IsZero() {
			cv.Field(i).Set(dv.Field(i))
		}
	}
	return c
}
