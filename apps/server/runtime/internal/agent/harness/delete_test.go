package harness

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 彻底删除: 装配方的 OnDelete 在删除的同一个事务里拿到整棵树 (顶层会话在前) 与工作空间, 它出错则删除回滚, 之后再删一次照常删掉.
func TestDeleteRunsTheAssemblersWorkInTheSameTransaction(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("worker"))
	ctx := context.Background()
	root, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 7, Role: "worker"})
	if err != nil {
		t.Fatal(err)
	}
	child := &session.Session{WorkspaceID: 7, Role: "worker", ParentSessionID: &root.ID, Depth: 1}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	var mu sync.Mutex
	var got []int64
	var gotWorkspace int64
	var fail atomic.Bool
	var tried atomic.Int32
	fail.Store(true)
	e.h.onDelete = func(ctx context.Context, tx *store.Store, workspaceID int64, ids []int64) error {
		tried.Add(1)
		if _, err := tx.Session(ctx, root.ID); err == nil {
			t.Error("the session row is already gone inside the transaction")
		}
		if fail.Load() {
			return boom
		}
		mu.Lock()
		got, gotWorkspace = ids, workspaceID
		mu.Unlock()
		return nil
	}
	// 失败的尝试由 once 退避重试, 调用方不等它: 只看失败过一次之后库里还在
	deleteCtx, cancel := context.WithCancel(ctx)
	go func() { _ = e.h.Delete(deleteCtx, root.ID) }()
	waitFor(t, "OnDelete failed once", func() bool { return tried.Load() > 0 })
	cancel()
	if _, err := e.st.Session(ctx, root.ID); err != nil {
		t.Fatalf("a failed OnDelete rolls the deletion back: %v", err)
	}
	fail.Store(false)
	if err := e.h.Delete(ctx, root.ID); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 || got[0] != root.ID || got[1] != child.ID || gotWorkspace != 7 {
		t.Fatalf("the whole tree, top level first: %v in %d", got, gotWorkspace)
	}
	if _, err := e.st.Session(ctx, child.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("deleted: %v", err)
	}
}
