// Package hook 是流水 (internal/journal) 的订阅者宿主: 事务提交后在进程内广播控制台事实, 并为 Motive 与各领域反应独立运行持久投递协程.
package hook

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/journal"
)

const SubscriberMotive = "motive"

const (
	// scanEvery 是兜底扫描间隔, 用于捕获跨进程写入与漏唤醒.
	scanEvery = 2 * time.Second
	// callTimeout 是单次投递超时上限.
	callTimeout = 60 * time.Second
	maxBackoff  = 5 * time.Minute
)

// Deliverer 实现 journal.Bus 并管理持久订阅者的后台投递协程.
type Deliverer struct {
	queue     *journal.Queue
	changes   *rt.ChangesHub
	motive    string
	reactions []Reaction
	wake      map[string]chan struct{}

	scan        time.Duration
	batch       int
	backoff     func(attempts int) time.Duration
	resyncRetry time.Duration
	pinged      time.Time // 最近一次探测 Motive 恢复的时间 (仅 Motive 投递协程读写)

	running atomic.Bool
	absent  atomic.Bool // 最近一次投递确认 Motive 不可用, 探测恢复后清除
	mu      sync.Mutex
	waiters map[*waiter]struct{}
}

func NewDeliverer(queue *journal.Queue, changes *rt.ChangesHub) *Deliverer {
	return newDeliverer(queue, changes, SubscriberMotive, reactions)
}

func newDeliverer(queue *journal.Queue, changes *rt.ChangesHub, motive string, rs []Reaction) *Deliverer {
	d := &Deliverer{
		queue:       queue,
		changes:     changes,
		motive:      motive,
		reactions:   rs,
		wake:        map[string]chan struct{}{motive: make(chan struct{}, 1)},
		scan:        scanEvery,
		batch:       motiveBatch,
		backoff:     backoff,
		resyncRetry: maxBackoff,
		waiters:     map[*waiter]struct{}{},
	}
	for _, r := range rs {
		if r.Name == "" || len(r.Ops) == 0 || r.Run == nil || d.wake[r.subscriber()] != nil {
			panic(fmt.Sprintf("hook: invalid or duplicate reaction %q", r.Name))
		}
		d.wake[r.subscriber()] = make(chan struct{}, 1)
	}
	return d
}

// Routes 返回 Motive 与全部领域反应的流水订阅路由, 供服务端与 CLI 共用.
func Routes(audience MotiveAudience) []journal.Route {
	return routes(SubscriberMotive, reactions, audience)
}

func routes(motive string, rs []Reaction, audience MotiveAudience) []journal.Route {
	out := []journal.Route{{Subscriber: motive, Match: motiveRoute, Audience: motiveAudience(audience)}}
	for _, r := range rs {
		out = append(out, journal.Route{Subscriber: r.subscriber(), Match: r.match})
	}
	return out
}

// Committed 广播控制台事实并异步唤醒对应订阅者.
func (d *Deliverer) Committed(entries []journal.Committed) {
	d.publish(entries)
	for _, c := range entries {
		for _, s := range c.Subscribers {
			if ch := d.wake[s]; ch != nil {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
	}
}

// Run 为每个持久订阅者启动投递协程直至 ctx 结束; motive 为 nil 时跳过 Motive 消费.
func (d *Deliverer) Run(ctx context.Context, motive MotiveSync, deps ReactionDeps) {
	var wg sync.WaitGroup
	if motive != nil {
		d.running.Store(true)
		wg.Go(func() { d.loop(ctx, d.motive, func(ctx context.Context) bool { return d.motivePass(ctx, motive) }) })
	}
	for _, r := range d.reactions {
		wg.Go(func() {
			d.loop(ctx, r.subscriber(), func(ctx context.Context) bool { return d.reactionPass(ctx, r, deps) })
		})
	}
	wg.Wait()
	d.running.Store(false)
}

// loop 驱动单个订阅者的消费循环: 启动即扫一轮, 收到唤醒或到期后再扫, 满批则连续消费.
func (d *Deliverer) loop(ctx context.Context, subscriber string, pass func(context.Context) bool) {
	wake := d.wake[subscriber]
	t := time.NewTimer(0)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-t.C:
		}
		for pass(ctx) {
		}
		t.Reset(d.scan)
	}
}

func backoff(attempts int) time.Duration {
	if attempts >= 9 {
		return maxBackoff
	}
	return min(time.Second<<max(attempts, 0), maxBackoff)
}
