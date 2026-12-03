package store

import (
	"context"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// SessionsByID 一次取几个会话 (同 Session, 回收站里的也取); 不存在的不在结果里.
func TestSessionsByIDReadsSeveralSessionsAtOnce(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	var ids []int64
	for _, title := range []string{"甲", "乙"} {
		s := &session.Session{WorkspaceID: 1, Role: "agent", Status: session.Stopped, Title: title}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	if _, err := st.q.ExecContext(ctx, `UPDATE agent_sessions SET deleted_at=now() WHERE id=$1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	got, err := st.SessionsByID(ctx, []int64{ids[0], ids[1], 99999})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[ids[0]].Title != "甲" || got[ids[1]].Title != "乙" || got[ids[1]].DeletedAt == nil {
		t.Fatalf("按 id 取到的会话: %+v", got)
	}
	if empty, err := st.SessionsByID(ctx, nil); err != nil || len(empty) != 0 {
		t.Fatalf("没有 id 时返回空: %v %v", empty, err)
	}
}
