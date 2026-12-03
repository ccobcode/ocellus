package automator_test

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
)

// 定时: 到点时同一个事务里推进触发时间并写一条 timer 事件, 之后和别的事件走同一条路: 逐个投给这个 Automator 所有开着的开关,
// 每个开关一次调用, 它们收到的是同一个事件 id. 停机期间错过的多次触发合并为一次, 事件带上错过的次数.

type tick struct {
	Workspace int64
	EventID   int64
	Missed    int
}

func tickRule(name string, mu *sync.Mutex, ticks *[]tick) probe {
	return probe{name: name, rules: []automator.Rule{{Name: "tick", On: automator.Every(time.Second),
		Do: func(_ context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var p struct {
				Missed int `json:"missed"`
			}
			_ = ev.Decode(&p)
			mu.Lock()
			*ticks = append(*ticks, tick{s.Team().WorkspaceID, ev.ID, p.Missed})
			mu.Unlock()
			return nil, nil
		}}}}
}

func TestATimerFiresOnceForEveryEnabledSwitchWithTheMissedCount(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var mu sync.Mutex
	var ticks []tick
	p := tickRule("tm", &mu, &ticks)
	h0, eng0 := newStackWith(t, st, fakeModel{}, p)
	ensureTeam(t, eng0, 7, "tm:flow")
	ensureTeam(t, eng0, 8, "tm:flow")
	h0.Close(ctx)
	// 停机期间错过了好几次: 上次触发在 5.5 个间隔之前.
	before := time.Now()
	if err := runstore.New(st).SetTimer(ctx, "tm:flow/tick", before.Add(-5500*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "补发了一次, 投给两个已建团队的工作空间", func() bool { mu.Lock(); defer mu.Unlock(); return len(ticks) >= 2 })
	eng.Shutdown(ctx)
	mu.Lock()
	defer mu.Unlock()
	first := ticks[:2]
	if first[0].Workspace != 7 || first[1].Workspace != 8 || first[0].EventID != first[1].EventID || first[0].EventID <= 0 {
		t.Fatalf("逐个投给有团队的工作空间, 同一个事件 id: %+v", ticks)
	}
	if first[0].Missed != 4 { // 补发这一次之外错过了 4 次
		t.Fatalf("补发的事件应带上错过的次数: %+v", first)
	}
	last, ok, err := runstore.New(st).Timer(ctx, "tm:flow/tick")
	if err != nil || !ok || !last.After(before) {
		t.Fatalf("触发时间随事件一起推进了: %v %v %v", last, ok, err)
	}
}

// 没有记录的定时规则: 写下当前时间, 不触发; 之后每满一个间隔触发一次, 没有错过.
func TestATimerWithoutARecordStartsCountingFromNow(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var mu sync.Mutex
	var ticks []tick
	h, eng := start(t, st, tickRule("tn", &mu, &ticks))
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "tn:flow")
	waitFor(t, "写下了当前时间", func() bool { _, ok, _ := runstore.New(st).Timer(ctx, "tn:flow/tick"); return ok })
	mu.Lock()
	if len(ticks) != 0 {
		mu.Unlock()
		t.Fatalf("第一次登记不触发: %+v", ticks)
	}
	mu.Unlock()
	waitFor(t, "满一个间隔之后触发", func() bool { mu.Lock(); defer mu.Unlock(); return len(ticks) >= 1 })
	mu.Lock()
	defer mu.Unlock()
	if ticks[0].Missed != 0 {
		t.Fatalf("没有错过: %+v", ticks)
	}
}

// 没有开着的开关: 定时照常推进, 不写事件, 不调用规则.
func TestATimerWithoutEnabledSwitchesCallsNoRule(t *testing.T) {
	st, ctx := setup(t), context.Background()
	var calls atomic.Int32
	p := probe{name: "tz", rules: []automator.Rule{{Name: "tick", On: automator.Every(time.Second),
		Do: counting(&calls)}}}
	if err := runstore.New(st).SetTimer(ctx, "tz:flow/tick", time.Now().Add(-3*time.Second)); err != nil {
		t.Fatal(err)
	}
	// 自增的事件 id 用到了哪: 引擎跑过之后没变就是没写过事件.
	lastEvent := func() int {
		return countRows(t, rawDB(t), `SELECT COALESCE(pg_sequence_last_value(pg_get_serial_sequence('agent_events', 'id')::regclass), 0)`)
	}
	before := lastEvent()
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	waitFor(t, "定时推进了", func() bool {
		last, _, _ := runstore.New(st).Timer(ctx, "tz:flow/tick")
		return time.Since(last) < 2*time.Second
	})
	if wrote := lastEvent() - before; calls.Load() != 0 || wrote != 0 || pendingEvents(t, rawDB(t)) != 0 {
		t.Fatalf("没有开着的开关, 不写事件也不调用规则: 调用 %d, 写了 %d", calls.Load(), wrote)
	}
}
