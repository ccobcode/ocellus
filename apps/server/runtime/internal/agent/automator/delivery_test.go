package automator_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
	"github.com/ccobcode/ocellus/runtime/internal/sqldb"
)

// 驱动流转的事件都在同一张事件表里, 引擎一个协程按 id 逐条处理: 找出订阅它且条件满足的规则依次投给开着的开关, 处理完才删;
// 规则失败重试几次, 仍失败就跳过, 不挡后面的事件 (每次都超时的留着过一阵再投); 崩溃或关闭时事件还在, 重启后整条重做.

// putEvents 往事件表里按顺序写领域事件 (id 就是写入的先后), 载荷是 {"N": 序号, "workspace_id": 7}: 投给工作空间 7 的开关.
func putEvents(t *testing.T, st *store.Store, kinds ...string) {
	t.Helper()
	for i, kind := range kinds {
		ev := &session.Event{Source: session.SourceDomain, Kind: kind, Payload: json.RawMessage(fmt.Sprintf(`{"N":%d,"workspace_id":7}`, i+1))}
		if err := st.AppendEvent(context.Background(), ev); err != nil {
			t.Fatal(err)
		}
	}
}

func seqOf(ev automator.Event) int {
	var in struct{ N int }
	_ = ev.Decode(&in)
	return in.N
}

func pendingEvents(t *testing.T, db *sql.DB) int {
	t.Helper()
	return countRows(t, db, `SELECT count(*) FROM agent_events`)
}

// prepared 装配一个 Plugin 并打开它在工作空间 7 的开关, 不起引擎: 测试接着往事件表里写事件, 再起引擎.
func prepared(t *testing.T, st *store.Store, p probe) {
	t.Helper()
	h, eng := newStackWith(t, st, fakeModel{}, p)
	turnOn(t, eng, 7, p.name+":flow")
	h.Close(context.Background())
}

// 事件按 id 一条一条处理, 同一时间只跑一个动作; 一条事件上的规则按声明顺序执行; 没人订阅的事件直接删; 动作执行时事件还在表里, 处理完才删.
func TestEventsAreHandledOneAtATimeInIDOrderAndDeletedAfterwards(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var mu sync.Mutex
	var order []string
	var running, overlapped, stillThere atomic.Int32
	rule := func(name string) automator.Rule {
		return automator.Rule{Name: name, On: automator.OnDomain("t.x"),
			Do: func(ctx context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
				if running.Add(1) > 1 {
					overlapped.Add(1)
				}
				defer running.Add(-1)
				if countRows(t, db, `SELECT count(*) FROM agent_events WHERE id=$1`, ev.ID) == 1 {
					stillThere.Add(1)
				}
				time.Sleep(20 * time.Millisecond)
				mu.Lock()
				order = append(order, fmt.Sprintf("%s%d", name, seqOf(ev)))
				mu.Unlock()
				return nil, nil
			}}
	}
	p := probe{name: "ord", rules: []automator.Rule{rule("a"), rule("b")}}
	prepared(t, st, p)
	putEvents(t, st, "t.x", "t.x", "t.nobody", "t.x", "t.x")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "全部处理完, 事件表清空 (没人订阅的也删了)", func() bool { return pendingEvents(t, db) == 0 })
	mu.Lock()
	defer mu.Unlock()
	want := []string{"a1", "b1", "a2", "b2", "a4", "b4", "a5", "b5"}
	if fmt.Sprint(order) != fmt.Sprint(want) {
		t.Fatalf("处理顺序 = %v, 想要 %v", order, want)
	}
	if overlapped.Load() != 0 || stillThere.Load() != 8 {
		t.Fatalf("同一时间只跑一个动作, 处理完才删: 重叠 %d 次, 动作执行时事件还在表里 %d 次", overlapped.Load(), stillThere.Load())
	}
}

// 规则失败就重试, 一共 maxAttempts 次 (含 panic), 仍失败就跳过: 同一条事件上的其他规则照常执行, 后面的事件不受影响, 事件照样删掉.
func TestAFailingRuleIsRetriedThenSkippedWithoutBlockingLaterEvents(t *testing.T) {
	defer automator.SetRetry(3, 5*time.Millisecond)()
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var mu sync.Mutex
	attempts, succeeded, others := map[int]int{}, map[int]bool{}, map[int]int{}
	p := probe{name: "rt", rules: []automator.Rule{
		{Name: "flaky", On: automator.OnDomain("t.x"), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			n := seqOf(ev)
			mu.Lock()
			attempts[n]++
			a := attempts[n]
			mu.Unlock()
			switch {
			case n == 1: // 一直失败
				return nil, fmt.Errorf("第 %d 次失败", a)
			case n == 3 && a < 3: // 前两次失败, 第三次成功
				return nil, fmt.Errorf("第 %d 次失败", a)
			case n == 4: // 一直 panic
				panic("boom")
			}
			mu.Lock()
			succeeded[n] = true
			mu.Unlock()
			return nil, nil
		}},
		{Name: "steady", On: automator.OnDomain("t.x"), Do: func(_ context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			mu.Lock()
			others[seqOf(ev)]++
			mu.Unlock()
			return nil, nil
		}},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.x", "t.x", "t.x", "t.x", "t.x")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "全部处理完", func() bool { return pendingEvents(t, db) == 0 })
	time.Sleep(200 * time.Millisecond) // 跳过的事件不会再被做
	mu.Lock()
	defer mu.Unlock()
	if fmt.Sprint(attempts) != "map[1:3 2:1 3:3 4:3 5:1]" {
		t.Fatalf("各事件上 flaky 试了几次 = %v", attempts)
	}
	if succeeded[1] || !succeeded[2] || !succeeded[3] || succeeded[4] || !succeeded[5] {
		t.Fatalf("成功的事件 = %v", succeeded)
	}
	if fmt.Sprint(others) != "map[1:1 2:1 3:1 4:1 5:1]" {
		t.Fatalf("同一事件上的另一条规则每条各做一次 = %v", others)
	}
}

// 规则的条件 panic 视为不满足, 同一条事件上的其他规则照常执行.
func TestAPanickingConditionIsHarmlessToTheOtherRulesOnTheEvent(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var bad, good atomic.Int32
	p := probe{name: "pc", rules: []automator.Rule{
		{Name: "bad", On: automator.OnDomain("t.x"), When: func(automator.Event) bool { panic("boom") },
			Do: counting(&bad)},
		{Name: "good", On: automator.OnDomain("t.x"), Do: counting(&good)},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.x")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "处理完", func() bool { return pendingEvents(t, db) == 0 })
	if bad.Load() != 0 || good.Load() != 1 {
		t.Fatalf("条件 panic 的规则不执行, 另一条执行一次: bad=%d good=%d", bad.Load(), good.Load())
	}
}

// 崩溃或关闭时事件还在表里, 重启后整条重做 (所以动作必须幂等), 重做时事件的 id 不变: 关闭打断了动作的事件留着; 动作做完而删除没成的事件下一遍再做.
func TestAnEventTheCrashLeftBehindIsDoneAgain(t *testing.T) {
	t.Run("shutdown interrupts the action", func(t *testing.T) {
		st, db, ctx := setup(t), rawDB(t), context.Background()
		var block atomic.Bool
		block.Store(true)
		var entered, finished atomic.Int32
		var ids sync.Map
		entry := make(chan struct{}, 4)
		p := probe{name: "cr", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.x"),
			Do: func(ctx context.Context, _ *automator.Scope, ev automator.Event) ([]automator.Action, error) {
				ids.Store(ev.ID, true)
				entered.Add(1)
				entry <- struct{}{}
				if block.Load() {
					<-ctx.Done()
					return nil, ctx.Err()
				}
				finished.Add(1)
				return nil, nil
			}}}}
		prepared(t, st, p)
		putEvents(t, st, "t.x")
		h1, eng1 := start(t, st, p)
		waitCh(t, entry)
		eng1.Shutdown(ctx)
		h1.Close(ctx)
		if n := pendingEvents(t, db); n != 1 || finished.Load() != 0 {
			t.Fatalf("动作被关闭打断, 事件还在表里: 表里 %d, 做完 %d", n, finished.Load())
		}
		block.Store(false)
		h2, eng2 := start(t, st, p)
		defer func() { eng2.Shutdown(ctx); h2.Close(ctx) }()
		waitFor(t, "重启后整条重做", func() bool { return finished.Load() == 1 && pendingEvents(t, db) == 0 })
		if entered.Load() != 2 {
			t.Fatalf("动作一共进入 %d 次 (打断一次, 重做一次)", entered.Load())
		}
		n := 0
		ids.Range(func(any, any) bool { n++; return true })
		if n != 1 {
			t.Fatalf("重做的是同一条事件, id 不变: 见到 %d 个 id", n)
		}
	})
	t.Run("delete fails after the action finished", func(t *testing.T) {
		st, db, faults := openFaultStore(t)
		ctx := context.Background()
		var done atomic.Int32
		p := probe{name: "cd", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.x"),
			Do: counting(&done)}}}
		prepared(t, st, p)
		if _, err := db.Exec(`DELETE FROM agent_events`); err != nil { // 开关打开的事件没人订阅, 先清掉: 下面第一次删除的就是 t.x
			t.Fatal(err)
		}
		faults.fail("DELETE FROM agent_events", 1)
		putEvents(t, st, "t.x")
		h, eng := start(t, st, p)
		defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
		waitFor(t, "删除成功之后事件表清空", func() bool { return pendingEvents(t, db) == 0 })
		if done.Load() != 2 {
			t.Fatalf("删除失败的事件下一遍再做: 做了 %d 次", done.Load())
		}
	})
}

// 规则超过期限按失败算, 但下一次尝试要等它真正返回才开始 (不和它并发); 重试做成了, 后面的事件接着处理.
func TestARetryWaitsForTheAttemptThatTimedOut(t *testing.T) {
	defer automator.SetRuleTimeout(100 * time.Millisecond)()
	defer automator.SetRetry(3, 5*time.Millisecond)()
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var calls, running, overlapped, after atomic.Int32
	p := probe{name: "lt", rules: []automator.Rule{
		{Name: "late", On: automator.OnDomain("t.late"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			if running.Add(1) > 1 {
				overlapped.Add(1)
			}
			defer running.Add(-1)
			if calls.Add(1) == 1 {
				time.Sleep(400 * time.Millisecond) // 不理会 ctx, 过了期限才返回
			}
			return nil, nil
		}},
		{Name: "after", On: automator.OnDomain("t.after"), Do: counting(&after)},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.late", "t.after")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "超时的那次返回之后才重试, 重试做成了, 后面的事件也处理了", func() bool {
		return calls.Load() == 2 && after.Load() == 1 && pendingEvents(t, db) == 0
	})
	if overlapped.Load() != 0 {
		t.Fatal("重试和超时的那次并发了")
	}
}

// 规则每次都超时: 事件不丢, 留着过一阵再投; 在它投成之前, 同一开关后面的事件也等着, 次序不乱.
func TestAnEventWhoseRuleKeepsTimingOutIsKeptAndRedeliveredInOrder(t *testing.T) {
	defer automator.SetRuleTimeout(100 * time.Millisecond)()
	defer automator.SetRetry(3, 5*time.Millisecond)()
	defer automator.SetHold(time.Second, 300*time.Millisecond, time.Second)()
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var mu sync.Mutex
	var order []string
	var calls atomic.Int32
	p := probe{name: "lt", rules: []automator.Rule{
		{Name: "late", On: automator.OnDomain("t.late"), Do: func(ctx context.Context, _ *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			if calls.Add(1) <= 3 {
				<-ctx.Done() // 前三次都超时 (遵守 ctx)
				return nil, ctx.Err()
			}
			mu.Lock()
			order = append(order, "late")
			mu.Unlock()
			return nil, nil
		}},
		{Name: "after", On: automator.OnDomain("t.after"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			mu.Lock()
			order = append(order, "after")
			mu.Unlock()
			return nil, nil
		}},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.late", "t.after")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "三次超时之后事件留着", func() bool { return calls.Load() == 3 })
	time.Sleep(100 * time.Millisecond)
	if n := pendingEvents(t, db); n != 2 {
		t.Fatalf("一直超时的事件与同一开关后面的事件都该留着: 表里 %d 条", n)
	}
	mu.Lock()
	if len(order) != 0 {
		t.Fatalf("留着的事件投成之前, 同一开关后面的事件不该先投: %v", order)
	}
	mu.Unlock()
	waitFor(t, "退避到期后再投成了, 后面的事件接着投", func() bool { return pendingEvents(t, db) == 0 })
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(order, ",") != "late,after" {
		t.Fatalf("同一开关的事件按次序投: %v", order)
	}
}

// 一条事件留着时只占住它的开关: 别的开关的事件照常投.
func TestAHeldEventDoesNotHoldUpOtherSwitches(t *testing.T) {
	defer automator.SetRuleTimeout(100 * time.Millisecond)()
	defer automator.SetRetry(3, 5*time.Millisecond)()
	defer automator.SetHold(time.Second, time.Hour, time.Hour)()
	st, ctx := setup(t), context.Background()
	var other atomic.Int32
	p := probe{name: "lt", rules: []automator.Rule{
		{Name: "late", On: automator.OnDomain("t.late"), Do: func(ctx context.Context, _ *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}},
		{Name: "other", On: automator.OnDomain("t.other"), Do: counting(&other)},
	}}
	pre, preEng := newStackWith(t, st, fakeModel{}, p)
	turnOn(t, preEng, 7, "lt:flow")
	turnOn(t, preEng, 8, "lt:flow")
	pre.Close(ctx)
	for _, ev := range []session.Event{
		{Source: session.SourceDomain, Kind: "t.late", Payload: json.RawMessage(`{"workspace_id":7}`)},
		{Source: session.SourceDomain, Kind: "t.other", Payload: json.RawMessage(`{"workspace_id":7}`)},
		{Source: session.SourceDomain, Kind: "t.other", Payload: json.RawMessage(`{"workspace_id":8}`)},
	} {
		if err := st.AppendEvent(ctx, &ev); err != nil {
			t.Fatal(err)
		}
	}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "别的开关的事件照常投", func() bool { return other.Load() == 1 })
	time.Sleep(300 * time.Millisecond)
	if other.Load() != 1 {
		t.Fatalf("同一开关 (工作空间 7) 后面的事件不该越过留着的事件: other=%d", other.Load())
	}
}

// 超时之后过了 stuckGrace 还没返回 (不理会 ctx): 不再重试 (不和它并发), 事件留着; 它返回之后再投, 事件不丢.
func TestARuleThatIgnoresItsContextIsNotRetriedConcurrently(t *testing.T) {
	defer automator.SetRuleTimeout(100 * time.Millisecond)()
	defer automator.SetRetry(3, 5*time.Millisecond)()
	defer automator.SetHold(200*time.Millisecond, 300*time.Millisecond, time.Second)()
	st, db, ctx := setup(t), rawDB(t), context.Background()
	release := make(chan struct{})
	var releaseOnce sync.Once
	doRelease := func() { releaseOnce.Do(func() { close(release) }) }
	var calls, running, overlapped atomic.Int32
	p := probe{name: "lt", rules: []automator.Rule{
		{Name: "late", On: automator.OnDomain("t.late"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			if running.Add(1) > 1 {
				overlapped.Add(1)
			}
			defer running.Add(-1)
			if calls.Add(1) == 1 {
				<-release // 不理会 ctx
			}
			return nil, nil
		}},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.late")
	h, eng := start(t, st, p)
	defer func() { doRelease(); eng.Shutdown(ctx); h.Close(ctx) }()
	time.Sleep(800 * time.Millisecond)
	if calls.Load() != 1 || pendingEvents(t, db) != 1 {
		t.Fatalf("没返回的那次之后不该再试, 事件留着: calls=%d events=%d", calls.Load(), pendingEvents(t, db))
	}
	doRelease()
	waitFor(t, "它返回之后再投成了", func() bool { return calls.Load() == 2 && pendingEvents(t, db) == 0 })
	if overlapped.Load() != 0 {
		t.Fatal("两次尝试并发了")
	}
}

// 关闭只等到 ctx 的期限: 不理会 ctx 的动作杀不掉, 不能因此拖住整个关闭流程.
func TestShutdownGivesUpOnAnActionThatIgnoresItsContext(t *testing.T) {
	st := setup(t)
	ctx := context.Background()
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	p := probe{name: "stuck", rules: []automator.Rule{{
		Name: "r", On: automator.OnDomain("t.stuck"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			once.Do(func() { close(entered) })
			<-release // 不理会 ctx
			return nil, nil
		}}}}
	h, eng := start(t, st, p)
	defer func() { close(release); eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "stuck:flow")
	eng.Ingest("t.stuck", map[string]int64{"workspace_id": 7})
	<-entered
	sctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	begin := time.Now()
	if err := eng.Shutdown(sctx); err == nil {
		t.Fatalf("动作没退出, Shutdown 应返回 ctx 的错误")
	}
	if d := time.Since(begin); d > 3*time.Second {
		t.Fatalf("Shutdown 应在期限内返回: %v", d)
	}
}

// 关闭之后不留协程, 也不占着连接.
func TestShutdownLeavesNoGoroutinesAndNoBusyConnections(t *testing.T) {
	db, err := sqldb.Open(context.Background(), storetest.URL(t), dbSchema(t)) // 生产的连接池
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var n atomic.Int32
	p := probe{name: "sd", rules: []automator.Rule{
		{Name: "r", On: automator.OnDomain("t.x"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			n.Add(1)
			time.Sleep(5 * time.Millisecond)
			return nil, nil
		}},
		{Name: "tick", On: automator.Every(time.Second), Do: actions()},
	}}
	before := runtime.NumGoroutine()
	h, eng := start(t, st, p)
	turnOn(t, eng, 7, "sd:flow")
	for i := 0; i < 40; i++ {
		eng.Ingest("t.x", map[string]int64{"workspace_id": 7})
	}
	waitFor(t, "有活在做", func() bool { return n.Load() >= 10 })
	if err := eng.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	h.Close(ctx)
	waitFor(t, "协程都退出了", func() bool { return runtime.NumGoroutine() <= before+2 })
	// 取消 ctx 时 database/sql 在 Tx.awaitDone 协程里回滚并归还连接, 调用方的 Rollback 先返回 ErrTxDone,
	// 所以 Shutdown 返回后连接要再等一次回滚的往返才归还.
	waitFor(t, "池里的连接都归还了", func() bool { return db.Stats().InUse == 0 })
}

// 插件重载 (PrepareReconfigure) 发生在一次投递的两次尝试之间: 重试按当前配置取规则, 投给新装配的那一条, 不再调旧的.
func TestARetryAfterAReloadGoesToTheReloadedRule(t *testing.T) {
	defer automator.SetRetry(3, 5*time.Millisecond)()
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var oldCalls, newCalls atomic.Int32
	var engine atomic.Pointer[automator.Engine]
	reloaded := automator.Automator{ID: "lt:flow", Roles: []string{"lt:worker"}, Rules: []automator.Rule{
		{Name: "r", On: automator.OnDomain("t.x"), Do: counting(&newCalls)},
	}}
	p := probe{name: "lt", rules: []automator.Rule{
		{Name: "r", On: automator.OnDomain("t.x"), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			oldCalls.Add(1)
			for engine.Load() == nil {
				time.Sleep(5 * time.Millisecond)
			}
			apply, err := engine.Load().PrepareReconfigure(reloaded)
			if err != nil {
				return nil, err
			}
			apply()
			return nil, errors.New("插件已卸载")
		}},
	}}
	prepared(t, st, p)
	putEvents(t, st, "t.x")
	h, eng := start(t, st, p)
	engine.Store(eng)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "重试投给了重载后的规则", func() bool { return newCalls.Load() == 1 && pendingEvents(t, db) == 0 })
	if oldCalls.Load() != 1 {
		t.Fatalf("旧规则只该被调一次: %d", oldCalls.Load())
	}
}

// 不带 key 的 send: 同一条事件重做 (删除失败, 下一遍再做) 时不重复入队; 事件处理完, 宿主给它配的发送记录删掉.
func TestASendWithoutAKeyIsNotEnqueuedTwiceWhenTheEventIsRedone(t *testing.T) {
	st, db, faults := openFaultStore(t)
	ctx := context.Background()
	var runs atomic.Int32
	p := probe{name: "ks", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.x"),
		Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			runs.Add(1)
			return []automator.Action{{Type: automator.ActionSend, Label: "w", Text: "只入队一次"}}, nil
		}}}}
	h0, eng0 := newStackWith(t, st, fakeModel{}, p)
	sw := turnOn(t, eng0, 7, "ks:flow")
	w := ownedSession(t, h0, sw.ID, 7, "w", "ks:worker", "")
	h0.Close(ctx)
	if _, err := db.Exec(`DELETE FROM agent_events`); err != nil {
		t.Fatal(err)
	}
	faults.fail("DELETE FROM agent_events", 1)
	putEvents(t, st, "t.x")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "事件重做了一次后删掉", func() bool { return runs.Load() == 2 && pendingEvents(t, db) == 0 })
	// 每次入队一行输入 (处理过的也留着)
	said := func() int {
		return countRows(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND text='只入队一次'`, w)
	}
	waitFor(t, "输入到了会话", func() bool { return said() >= 1 })
	time.Sleep(200 * time.Millisecond)
	if n := said(); n != 1 {
		t.Fatalf("重做的事件不该再入队一次: %d 次", n)
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_team_sends WHERE key LIKE 'ocellus:event:%'`); n != 0 {
		t.Fatalf("事件处理完, 默认键的发送记录应删掉: 还有 %d 条", n)
	}
}

// 事件与它的默认键发送记录在一个事务里删: 删记录失败时事件也留着, 下一遍一起删, 记录不会留在表里.
func TestAnEventAndItsSendRecordsAreDeletedTogether(t *testing.T) {
	st, db, faults := openFaultStore(t)
	ctx := context.Background()
	var runs atomic.Int32
	p := probe{name: "kd", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.x"),
		Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) {
			runs.Add(1)
			return []automator.Action{{Type: automator.ActionSend, Label: "w", Text: "go"}}, nil
		}}}}
	h0, eng0 := newStackWith(t, st, fakeModel{}, p)
	sw := turnOn(t, eng0, 7, "kd:flow")
	ownedSession(t, h0, sw.ID, 7, "w", "kd:worker", "")
	h0.Close(ctx)
	if _, err := db.Exec(`DELETE FROM agent_events`); err != nil {
		t.Fatal(err)
	}
	faults.fail("DELETE FROM agent_team_sends", 1)
	putEvents(t, st, "t.x")
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "the event is redone once and then deleted", func() bool { return runs.Load() == 2 && pendingEvents(t, db) == 0 })
	if n := countRows(t, db, `SELECT count(*) FROM agent_team_sends WHERE key LIKE 'ocellus:event:%'`); n != 0 {
		t.Fatalf("the event's send records go with it: %d left", n)
	}
}
