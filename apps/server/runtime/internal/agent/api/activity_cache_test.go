package api

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// 动态的短时缓存: 同时缺的十个请求只查一次, 有效期内不再查, 过期再查; 查询出错不记下; 自己的 ctx 先取消的请求先回,
// 查询照样替等着的请求做完.
func TestActivityCacheSharesOneLoad(t *testing.T) {
	var c activityCache
	var calls atomic.Int32
	release := make(chan struct{})
	load := func(context.Context) (*harness.Activity, error) {
		calls.Add(1)
		<-release
		return &harness.Activity{}, nil
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	got := make([]*harness.Activity, 10)
	for i := range got {
		wg.Go(func() {
			a, err := c.get(ctx, "k", time.Minute, load)
			if err != nil {
				t.Error(err)
			}
			got[i] = a
		})
	}
	for calls.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Fatalf("同时缺的只查一次: %d", n)
	}
	for _, a := range got {
		if a != got[0] {
			t.Fatal("十个请求拿到同一份结果")
		}
	}
	if a, _ := c.get(ctx, "k", time.Minute, load); a != got[0] || calls.Load() != 1 {
		t.Fatalf("有效期内不再查: %d", calls.Load())
	}
	if _, _ = c.get(ctx, "k", 0, load); calls.Load() != 2 {
		t.Fatalf("过期再查: %d", calls.Load())
	}

	failing := func(context.Context) (*harness.Activity, error) { calls.Add(1); return nil, errors.New("库卡住了") }
	if _, err := c.get(ctx, "bad", time.Minute, failing); err == nil {
		t.Fatal("查询出错照样报错")
	}
	if _, err := c.get(ctx, "bad", time.Minute, failing); err == nil || calls.Load() != 4 {
		t.Fatalf("出错不记下, 下一次再查: %d", calls.Load())
	}

	slow := make(chan struct{})
	slowLoad := func(lctx context.Context) (*harness.Activity, error) {
		<-slow
		if lctx.Err() != nil {
			return nil, lctx.Err()
		}
		return &harness.Activity{}, nil
	}
	cancelled, cancel := context.WithCancel(ctx)
	first := make(chan error, 1)
	go func() {
		_, err := c.get(cancelled, "slow", time.Minute, slowLoad)
		first <- err
	}()
	second := make(chan *harness.Activity, 1)
	go func() {
		time.Sleep(10 * time.Millisecond)
		a, _ := c.get(ctx, "slow", time.Minute, slowLoad)
		second <- a
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("取消的请求先回: %v", err)
	}
	close(slow)
	if a := <-second; a == nil {
		t.Fatal("发起查询的请求取消了, 查询照样替等着的请求做完")
	}
}
