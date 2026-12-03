package store

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 事件表的观察者在写了事件的提交之后被叫一声 (连接池上的写当场), 回滚的不叫; 退订之后不再叫. 同一个工作空间的同种事件只写一条.
func TestEventWatchersHearCommittedWrites(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	var heard atomic.Int32
	st.WatchEvents(func() { heard.Add(1) })
	if err := st.AppendEvent(ctx, &session.Event{Source: "domain", Kind: "k"}); err != nil || heard.Load() != 1 {
		t.Fatalf("pool write: %d %v", heard.Load(), err)
	}
	boom := errors.New("boom")
	if err := st.InTx(ctx, func(tx *Tx) error {
		if err := tx.AppendEvent(ctx, &session.Event{Source: "domain", Kind: "k"}); err != nil {
			return err
		}
		if heard.Load() != 1 {
			t.Error("heard before the commit")
		}
		return boom
	}); !errors.Is(err, boom) || heard.Load() != 1 {
		t.Fatalf("rolled back: %d %v", heard.Load(), err)
	}
	if err := st.InTx(ctx, func(tx *Tx) error { return tx.AppendEvent(ctx, &session.Event{Source: "domain", Kind: "k"}) }); err != nil || heard.Load() != 2 {
		t.Fatalf("committed: %d %v", heard.Load(), err)
	}
	for i, want := range []bool{true, false} {
		if wrote, err := st.AppendWorkspaceEventOnce(ctx, "domain", "workspace.deleted", 7); err != nil || wrote != want {
			t.Fatalf("once #%d: %v %v", i, wrote, err)
		}
	}
	if heard.Load() != 3 {
		t.Fatalf("only the written one is heard: %d", heard.Load())
	}
	st.WatchEvents(nil)
	if err := st.AppendEvent(ctx, &session.Event{Source: "domain", Kind: "k"}); err != nil || heard.Load() != 3 {
		t.Fatalf("after stop: %d %v", heard.Load(), err)
	}
}
