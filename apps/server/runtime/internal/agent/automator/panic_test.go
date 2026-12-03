package automator_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
)

// 循环类的协程 (投递, 定时) 每一遍各自恢复 panic, 循环继续 —— 往指定循环的下一遍注入一次 panic, 之后照常处理.

// armPanicOnce 让名为 name 的循环的下一遍 panic 一次, 返回已经 panic 的次数.
func armPanicOnce(name string) (fired *atomic.Int32, restore func()) {
	var armed atomic.Bool
	armed.Store(true)
	fired = new(atomic.Int32)
	restore = automator.SetPassHook(func(n string) {
		if n == name && armed.CompareAndSwap(true, false) {
			fired.Add(1)
			panic("注入的 panic: " + name)
		}
	})
	return
}

func TestAPanicInOnePassOfTheDeliveryLoopDoesNotEndTheLoop(t *testing.T) {
	defer automator.SetPanicPause(10 * time.Millisecond)()
	st, ctx := setup(t), context.Background()
	var got atomic.Int32
	h, eng := start(t, st, probe{name: "pn", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.x"),
		Do: counting(&got)}}})
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "pn:flow")
	fired, restore := armPanicOnce("deliver")
	defer restore()
	eng.Ingest("t.x", map[string]int64{"workspace_id": 7})
	waitFor(t, "panic 之后事件照常处理", func() bool { return got.Load() == 1 && fired.Load() == 1 })
	eng.Ingest("t.x", map[string]int64{"workspace_id": 7})
	waitFor(t, "之后的事件也照常处理 (循环没有退出)", func() bool { return got.Load() == 2 })
}

func TestAPanicInOneTimerPassDoesNotEndTheTimerLoop(t *testing.T) {
	defer automator.SetPanicPause(10 * time.Millisecond)()
	st, ctx := setup(t), context.Background()
	var got atomic.Int32
	p := probe{name: "pt", rules: []automator.Rule{{Name: "tick", On: automator.Every(time.Second),
		Do: counting(&got)}}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "pt:flow")
	fired, restore := armPanicOnce("timer")
	defer restore()
	if err := runstore.New(st).SetTimer(ctx, "pt:flow/tick", time.Now().Add(-5*time.Second)); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "panic 之后定时照常触发", func() bool { return fired.Load() == 1 && got.Load() >= 1 })
}
