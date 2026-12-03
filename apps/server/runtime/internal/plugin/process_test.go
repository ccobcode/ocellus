package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type capabilityFunc func(context.Context, string, json.RawMessage) (any, error)

func (f capabilityFunc) Call(ctx context.Context, name string, args json.RawMessage) (any, error) {
	return f(ctx, name, args)
}

func TestProcessRoundTripAndCapabilityCall(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "plugin.js")
	if err := os.WriteFile(entry, []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input: process.stdin});
for await (const line of rl) {
  const req = JSON.parse(line);
  if (req.method === 'plugin.manifest') {
    process.stdout.write(JSON.stringify({id:req.id,result:{}})+'\n');
  } else if (req.method === 'tool.call') {
    process.stdout.write(JSON.stringify({id:'cb1',method:'capability.call',params:{capability:'echo',args:{value:42}}})+'\n');
  } else if (req.method === 'capability.result') {
    // Not used.
  } else if (req.id === 'cb1') {
    process.stdout.write(JSON.stringify({id:'host-2',result:{output:'answer='+req.result.value}})+'\n');
  } else if (req.method === 'plugin.shutdown') {
    process.stdout.write(JSON.stringify({id:req.id,result:null})+'\n');
    process.exit(0);
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "demo", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	var manifest Manifest
	if err := p.call(context.Background(), "plugin.manifest", nil, nil, &manifest); err != nil {
		t.Fatal(err)
	}
	var out struct {
		Output string `json:"output"`
	}
	caps := capabilityFunc(func(_ context.Context, name string, _ json.RawMessage) (any, error) {
		if name != "echo" {
			t.Fatalf("capability = %s", name)
		}
		return map[string]any{"value": 42}, nil
	})
	if err := p.call(context.Background(), "tool.call", nil, caps, &out); err != nil {
		t.Fatal(err)
	}
	if out.Output != "answer=42" {
		t.Fatalf("output = %q", out.Output)
	}
}

// setDrainWait 改关闭时等在途调用的时长 (测试用), 返回恢复函数.
func setDrainWait(d time.Duration) func() {
	old := drainWait
	drainWait = d
	return func() { drainWait = old }
}

// slowPlugin 是一个测试插件: slow 过 delay 毫秒才回答, hang 一直不回答 (exitAfter 大于 0 时过这么多毫秒退出),
// seen 回答它收到过的方法 (按先后), 其余立刻回答方法名; plugin.shutdown 回答后退出.
func slowPlugin(t *testing.T, delay, exitAfter int) *process {
	t.Helper()
	dir := t.TempDir()
	src := fmt.Sprintf(`
import readline from 'node:readline';
const seen = [];
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
const rl = readline.createInterface({input: process.stdin});
for await (const line of rl) {
  const req = JSON.parse(line);
  seen.push(req.method);
  if (req.method === 'slow') setTimeout(() => reply(req.id, 'slow done'), %d);
  else if (req.method === 'hang') { if (%d > 0) setTimeout(() => process.exit(3), %d); }
  else if (req.method === 'seen') reply(req.id, seen);
  else if (req.method === 'plugin.shutdown') { reply(req.id, null); process.exit(0); }
  else reply(req.id, req.method);
}
`, delay, exitAfter, exitAfter)
	if err := os.WriteFile(filepath.Join(dir, "plugin.js"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "slow", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}

// 调用方的期限到了就返回 ctx 的错误, 不等插件回答.
func TestCallReturnsWhenItsContextEnds(t *testing.T) {
	t.Cleanup(setDrainWait(100 * time.Millisecond))
	p := slowPlugin(t, 3000, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	begin := time.Now()
	err := p.call(ctx, "slow", nil, nil, nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("期限到了应返回 ctx 的错误: %v", err)
	}
	if d := time.Since(begin); d > time.Second {
		t.Fatalf("应在期限前后返回, 用了 %s", d)
	}
}

// 名额被一个慢请求占着时, 后来的调用等名额也看自己的期限: 到期返回, 不发给插件. 慢请求的回包迟到时丢掉, 不交给后面的调用;
// 名额等它的回包到了才还.
func TestAnExpiredCallIsNeverSentAndALateReplyIsDropped(t *testing.T) {
	p := slowPlugin(t, 1500, 0)
	slowErr := make(chan error, 1)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		slowErr <- p.call(ctx, "slow", nil, nil, nil)
	}()
	time.Sleep(100 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	begin := time.Now()
	err := p.call(ctx, "queued", nil, nil, nil)
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(begin) > time.Second {
		t.Fatalf("等名额的调用到期应返回 ctx 的错误: %v (%s)", err, time.Since(begin))
	}
	if err := <-slowErr; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("慢请求到期应返回 ctx 的错误: %v", err)
	}
	var seen []string
	if err := p.call(context.Background(), "seen", nil, nil, &seen); err != nil {
		t.Fatal(err)
	}
	if strings.Join(seen, ",") != "slow,seen" {
		t.Fatalf("过期的调用不该发给插件, 迟到的回包不该交给后面的调用: 插件收到 %v", seen)
	}
}

// 插件退出时, 在途的与等名额的调用都立刻失败 (不等各自的期限), 之后的调用报插件未运行.
func TestCallsFailAsSoonAsThePluginExits(t *testing.T) {
	p := slowPlugin(t, 0, 300)
	errs := make(chan error, 2)
	begin := time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		errs <- p.call(ctx, "hang", nil, nil, nil)
	}()
	time.Sleep(50 * time.Millisecond)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		errs <- p.call(ctx, "queued", nil, nil, nil)
	}()
	for range 2 {
		if err := <-errs; err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("插件退出时调用应立刻失败: %v", err)
		}
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("插件退出后调用应立刻失败, 用了 %s", d)
	}
	if err := p.call(context.Background(), "fast", nil, nil, nil); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("插件退出后的调用应报未运行: %v", err)
	}
}

// 关闭先等在途的调用做完, 但至多 drainWait: 一直不回的请求挡不住关闭 (plugin.shutdown 不经名额), 插件退出后它随即失败.
func TestCloseIsNotBlockedByAHungCall(t *testing.T) {
	t.Cleanup(setDrainWait(300 * time.Millisecond))
	p := slowPlugin(t, 0, 0)
	hung := make(chan error, 1)
	go func() { hung <- p.call(context.Background(), "hang", nil, nil, nil) }()
	time.Sleep(100 * time.Millisecond)
	begin := time.Now()
	p.close()
	if d := time.Since(begin); d < 250*time.Millisecond || d > 1500*time.Millisecond {
		t.Fatalf("关闭应等在途的调用至多 drainWait 再让插件退出, 用了 %s", d)
	}
	select {
	case err := <-hung:
		if err == nil {
			t.Fatal("插件退出后在途的调用应失败")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("插件退出后在途的调用没有返回")
	}
}

// 插件不读输入时: 写满管道的调用照样按自己的期限返回, 关闭照样走到结束进程, 都不卡在写上.
func TestAPluginThatStopsReadingBlocksNeitherCallsNorClose(t *testing.T) {
	t.Cleanup(setDrainWait(100 * time.Millisecond))
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.js"), []byte(`setInterval(() => {}, 1000);`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "deaf", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.cmd.Process.Kill() })
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	called := make(chan error, 1)
	go func() { called <- p.call(ctx, "big", strings.Repeat("x", 4<<20), nil, nil) }()
	select {
	case err := <-called:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("the call should end with its context: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call is stuck writing to a plugin that does not read")
	}
	closed := make(chan struct{})
	go func() { p.close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		t.Fatal("close is stuck writing to a plugin that does not read")
	}
	if state, _, _ := p.state(); state != stateExited {
		t.Fatalf("state after close = %s", state)
	}
}

// 收过口 (等到期限也没拿住名额) 的插件, 关闭时不再等一遍.
func TestCloseAfterAFailedDrainDoesNotWaitAgain(t *testing.T) {
	t.Cleanup(setDrainWait(time.Second))
	p := slowPlugin(t, 0, 0)
	go func() { _ = p.call(context.Background(), "hang", nil, nil, nil) }()
	time.Sleep(100 * time.Millisecond)
	if p.drain(drainWait) {
		t.Fatal("the drain should time out while the call hangs")
	}
	begin := time.Now()
	p.close()
	if d := time.Since(begin); d > 800*time.Millisecond {
		t.Fatalf("close waited for the call again after a failed drain: %s", d)
	}
}

// capPlugin 是一个测试插件: a 过 400 毫秒才回调宿主能力 echo, 拿到结果写进回答; withparent 带上自己的 id 作 parent 回调, badparent 带一个不在途的
// parent 回调; 能力调用报错时回答里写 "error:" 加说明. 其余立刻回答方法名.
func capPlugin(t *testing.T) *process {
	t.Helper()
	dir := t.TempDir()
	src := `
import readline from 'node:readline';
let cb = 0;
const waiting = new Map();
const out = (msg) => process.stdout.write(JSON.stringify(msg)+'\n');
const capability = (params) => new Promise((resolve) => { const id = 'cb' + (++cb); waiting.set(id, resolve); out({id, method:'capability.call', params}); });
const answer = (r) => r.error ? 'error:' + r.error.message : r.result;
const rl = readline.createInterface({input: process.stdin});
for await (const line of rl) {
  const msg = JSON.parse(line);
  if (waiting.has(msg.id)) { const resolve = waiting.get(msg.id); waiting.delete(msg.id); resolve(msg); continue; }
  if (msg.method === 'a') setTimeout(async () => out({id: msg.id, result: answer(await capability({capability:'echo', args:{}}))}), 400);
  else if (msg.method === 'withparent') capability({capability:'echo', args:{}, parent: msg.id}).then((r) => out({id: msg.id, result: answer(r)}));
  else if (msg.method === 'badparent') capability({capability:'echo', args:{}, parent: 'host-999'}).then((r) => out({id: msg.id, result: answer(r)}));
  else if (msg.method === 'plugin.shutdown') { out({id: msg.id, result: null}); process.exit(0); }
  else out({id: msg.id, result: msg.method});
}
`
	if err := os.WriteFile(filepath.Join(dir, "plugin.js"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "caps", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.close)
	return p
}

// 调用方期限到了先返回, 插件还在处理那次调用时发来的能力调用: 照那次调用的能力答 (不交给排在后面的调用), 用的 ctx 不随调用方取消.
func TestACapabilityCallBelongsToTheCallThatIssuedItEvenAfterItsCallerGaveUp(t *testing.T) {
	p := capPlugin(t)
	type answered struct {
		by      string
		expired bool
	}
	got := make(chan answered, 4)
	capsOf := func(name string) Capabilities {
		return capabilityFunc(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
			got <- answered{by: name, expired: ctx.Err() != nil}
			return name, nil
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := p.call(ctx, "a", nil, capsOf("A"), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a 的调用方期限到了应先返回: %v", err)
	}
	var out string
	if err := p.call(context.Background(), "b", nil, capsOf("B"), &out); err != nil || out != "b" {
		t.Fatalf("b 排在 a 的回答之后照常做完: %q %v", out, err)
	}
	select {
	case a := <-got:
		if a.by != "A" || a.expired {
			t.Fatalf("a 期间的能力调用应由 a 的能力答, ctx 不随调用方取消: %+v", a)
		}
	default:
		t.Fatal("a 期间的能力调用没有被回答")
	}
	select {
	case extra := <-got:
		t.Fatalf("多出来的能力调用: %+v", extra)
	default:
	}
}

// 能力调用带了 parent: 是在途的那次调用就照它答, 不是就拒答.
func TestACapabilityCallNamingItsParentIsCheckedAgainstTheCallInFlight(t *testing.T) {
	p := capPlugin(t)
	caps := capabilityFunc(func(context.Context, string, json.RawMessage) (any, error) { return "ok", nil })
	var out string
	if err := p.call(context.Background(), "withparent", nil, caps, &out); err != nil || out != "ok" {
		t.Fatalf("parent 是在途的调用时照它答: %q %v", out, err)
	}
	if err := p.call(context.Background(), "badparent", nil, caps, &out); err != nil || !strings.HasPrefix(out, "error:") {
		t.Fatalf("parent 不在途时拒答: %q %v", out, err)
	}
}

// 收口: 等在途的调用做完才返回, 之后的调用不发给插件; 撤销收口后照常发出. 收口之后关闭, 排着的调用随插件退出失败.
func TestDrainWaitsForTheCallInFlightAndHoldsBackTheRest(t *testing.T) {
	p := slowPlugin(t, 500, 0)
	slowDone := make(chan error, 1)
	go func() { slowDone <- p.call(context.Background(), "slow", nil, nil, nil) }()
	time.Sleep(100 * time.Millisecond)
	begin := time.Now()
	if !p.drain(5 * time.Second) {
		t.Fatal("在途的调用做完后应收口成功")
	}
	if err := <-slowDone; err != nil {
		t.Fatalf("收口不打断在途的调用: %v", err)
	}
	if d := time.Since(begin); d < 300*time.Millisecond {
		t.Fatalf("收口应等在途的调用做完, 只等了 %s", d)
	}
	queued := make(chan error, 1)
	go func() { queued <- p.call(context.Background(), "after", nil, nil, nil) }()
	time.Sleep(200 * time.Millisecond)
	select {
	case err := <-queued:
		t.Fatalf("收口期间的调用不该发出: %v", err)
	default:
	}
	p.undrain()
	if err := <-queued; err != nil {
		t.Fatalf("撤销收口后照常发出: %v", err)
	}
	var seen []string
	if err := p.call(context.Background(), "seen", nil, nil, &seen); err != nil || strings.Join(seen, ",") != "slow,after,seen" {
		t.Fatalf("插件收到的: %v %v", seen, err)
	}

	p.drain(time.Second)
	held := make(chan error, 1)
	go func() { held <- p.call(context.Background(), "late", nil, nil, nil) }()
	time.Sleep(100 * time.Millisecond)
	p.close()
	select {
	case err := <-held:
		if err == nil {
			t.Fatal("关闭后排着的调用应失败")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("关闭后排着的调用没有返回")
	}
}

// 插件 stderr 里超长的一行截断着记, 之后的行照常读照常记: 不读管道插件会卡在写 stderr 上.
func TestStderrKeepsDrainingAfterAnOverlongLine(t *testing.T) {
	var logged strings.Builder
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	r, w := io.Pipe()
	done := make(chan struct{})
	go func() { defer close(done); (&process{id: "demo"}).logErrors(r) }()
	go func() {
		_, _ = w.Write([]byte(strings.Repeat("x", 3*maxLogLine) + "\nafter\n"))
		_ = w.Close()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("logErrors stopped draining stderr")
	}
	out := logged.String()
	if !strings.Contains(out, "plugin=demo line="+strings.Repeat("x", 100)) || !strings.Contains(out, "(truncated)") ||
		!strings.Contains(out, "plugin=demo line=after\n") || len(out) > 2*maxLogLine {
		t.Fatalf("log = %.300q... (%d bytes)", out, len(out))
	}
}

// logRecords 把这个测试期间的日志记进返回的缓冲 (测试结束时换回原来的).
func logRecords(t *testing.T) *strings.Builder {
	t.Helper()
	var buf strings.Builder
	var mu sync.Mutex
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(writerFunc(func(b []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return buf.Write(b)
	}), nil)))
	t.Cleanup(func() { slog.SetDefault(old) })
	return &buf
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(b []byte) (int, error) { return f(b) }

// 进程自己退出 (没被宿主请退) 时: 记一条 plugin exited 的警告, 状态是 exited, 带退出的错误与时刻.
func TestAnExitedPluginIsLoggedAndReported(t *testing.T) {
	logs := logRecords(t)
	p := slowPlugin(t, 0, 100)
	if state, _, _ := p.state(); state != stateRunning {
		t.Fatalf("刚起来的状态 = %s", state)
	}
	_ = p.call(context.Background(), "hang", nil, nil, nil)
	state, err, since := p.state()
	if state != stateExited || err == nil || since.IsZero() {
		t.Fatalf("退出后的状态 = %s %v %v", state, err, since)
	}
	if !strings.Contains(logs.String(), "level=WARN msg=\"plugin exited\" plugin=slow") {
		t.Fatalf("应有 plugin exited 的警告: %s", logs.String())
	}
}

// 名额被一个调用方已经放弃的调用占着, 超过 stuckAfter 时状态是 stuck; 调用方还在等的不算.
func TestAPluginHeldByAnAbandonedCallIsStuck(t *testing.T) {
	old := stuckAfter
	stuckAfter = 200 * time.Millisecond
	t.Cleanup(func() { stuckAfter = old })
	t.Cleanup(setDrainWait(50 * time.Millisecond))
	p := slowPlugin(t, 0, 0)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := p.call(ctx, "hang", nil, nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("hang: %v", err)
	}
	if state, _, _ := p.state(); state != stateRunning {
		t.Fatalf("刚放弃时仍是 running: %s", state)
	}
	time.Sleep(300 * time.Millisecond)
	if state, err, since := p.state(); state != stateStuck || err == nil || since.IsZero() {
		t.Fatalf("放弃超过 stuckAfter 后 = %s %v %v", state, err, since)
	}
}

// Re-entrant RPC into the same plugin process during a capability callback fails fast instead of deadlocking on the single slot.
func TestReentrantCallInsideCapabilityFailsFast(t *testing.T) {
	dir := t.TempDir()
	entry := filepath.Join(dir, "plugin.js")
	if err := os.WriteFile(entry, []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input: process.stdin});
let pendingHost = null;
for await (const line of rl) {
  const msg = JSON.parse(line);
  if (msg.method === 'http.handle') {
    pendingHost = msg.id;
    process.stdout.write(JSON.stringify({id:'cb1',method:'capability.call',params:{capability:'reenter',args:{},parent:msg.id}})+'\n');
  } else if (msg.id === 'cb1') {
    process.stdout.write(JSON.stringify({id:pendingHost,result:{err:msg.error?.message ?? ''}})+'\n');
  } else if (msg.method === 'plugin.shutdown') {
    process.stdout.write(JSON.stringify({id:msg.id,result:null})+'\n');
    process.exit(0);
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := startProcess(context.Background(), Config{ID: "demo", Entry: "plugin.js"}, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.close()
	caps := capabilityFunc(func(ctx context.Context, _ string, _ json.RawMessage) (any, error) {
		var ignored any
		// Even after context.WithoutCancel, the same-process re-entrancy marker stays attached.
		return nil, p.call(context.WithoutCancel(ctx), "team.skills", nil, nil, &ignored)
	})
	start := time.Now()
	var out struct {
		Err string `json:"err"`
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.call(ctx, "http.handle", nil, caps, &out); err != nil {
		t.Fatalf("http.handle should complete promptly: %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("re-entrant call blocked instead of failing fast: %v", time.Since(start))
	}
	if !strings.Contains(out.Err, "re-entrant call team.skills") {
		t.Fatalf("expected re-entrant error, got %q", out.Err)
	}
}
