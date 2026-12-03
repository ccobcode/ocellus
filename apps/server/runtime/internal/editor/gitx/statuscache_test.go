package gitx

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 没标脏时给缓存, 标脏之后重算; 只标这个工作空间的仓库; 同时来的读者合用一次计算; 算的期间又标脏了, 那次的结果不算新.
func TestStatusCacheRecomputesOnlyWhenDirty(t *testing.T) {
	ctx := context.Background()
	var c StatusCache
	var calls atomic.Int32
	read := func(context.Context) (*Status, error) {
		calls.Add(1)
		return &Status{}, nil
	}
	for range 3 {
		if _, err := c.Read(ctx, 1, "/r", read); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("a clean status should come from the cache: %d computations", calls.Load())
	}
	c.Dirty(2)
	_, _ = c.Read(ctx, 1, "/r", read)
	if calls.Load() != 1 {
		t.Fatal("marking another workspace dirty recomputed this one")
	}
	c.Dirty(1)
	_, _ = c.Read(ctx, 1, "/r", read)
	if calls.Load() != 2 {
		t.Fatalf("a dirty status should be recomputed: %d", calls.Load())
	}

	calls.Store(0)
	c.Dirty(1)
	release := make(chan struct{})
	slow := func(context.Context) (*Status, error) {
		calls.Add(1)
		<-release
		return &Status{}, nil
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { _, _ = c.Read(ctx, 1, "/r", slow) })
	}
	time.Sleep(50 * time.Millisecond)
	c.Dirty(1) // 算的期间又变了
	close(release)
	wg.Wait()
	// 第一个读者算的期间标了脏: 排在后面的一个重算, 其余的用它的结果
	if n := calls.Load(); n != 2 {
		t.Fatalf("four readers with a change mid-way should compute twice: %d", n)
	}
	_, _ = c.Read(ctx, 1, "/r", read)
	if n := calls.Load(); n != 2 {
		t.Fatalf("the status computed after the change is fresh: %d", n)
	}
}
