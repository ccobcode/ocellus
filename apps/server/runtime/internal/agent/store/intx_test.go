package store

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// InTx 的回调 panic (上层收住了): 事务要回滚, 连接要还回池里. 测试库只有一个连接, 事务漏关的话下一次读会卡住.
func TestInTxRollsBackWhenTheCallbackPanics(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	st, err := Open(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	s := &session.Session{WorkspaceID: 1, Role: "r", Title: "before"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("panic 应照旧往上抛")
			}
		}()
		_ = st.InTx(ctx, func(tx *Tx) error {
			if _, err := tx.Session(ctx, s.ID); err != nil {
				return err
			}
			if _, err := tx.q.ExecContext(ctx, `UPDATE agent_sessions SET title='during' WHERE id=$1`, s.ID); err != nil {
				return err
			}
			panic("boom inside tx")
		})
	}()
	if n := db.Stats().InUse; n != 0 {
		t.Fatalf("连接没还回池里: in-use=%d", n)
	}
	rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	got, err := st.Session(rctx, s.ID)
	if err != nil {
		t.Fatalf("panic 之后读会话: %v", err)
	}
	if got.Title != "before" {
		t.Fatalf("事务里的改动应被回滚: title=%q", got.Title)
	}
}
