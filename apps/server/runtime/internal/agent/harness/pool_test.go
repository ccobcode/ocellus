package harness

import (
	"context"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// 同一条助手回复里并行派生 3 个子会话并等它们 (run_in_background=false), 库与连接池照生产 (sqldb.Open): 多个执行单元同时读写,
// 写者在写锁上排队, 读者与写者并行. 子会话都要跑完, 父会话的这一轮正常结束; 跑 20 次, 一次都不能卡住.
func TestThreeParallelSpawnsAllFinishOnTheProductionPool(t *testing.T) {
	db := storetest.OpenPool(t)
	m := &scriptModel{handler: func(r string, req loop.Request, step int) (loop.Reply, error) {
		if r != "parent" {
			time.Sleep(20 * time.Millisecond)
			return text("child done"), nil
		}
		switch step {
		case 0:
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "a", Name: "SessionSpawn", Input: []byte(`{"description":"a","prompt":"do a","role":"child","run_in_background":false}`)},
				{Type: "tool_call", ToolUseID: "b", Name: "SessionSpawn", Input: []byte(`{"description":"b","prompt":"do b","role":"child","run_in_background":false}`)},
				{Type: "tool_call", ToolUseID: "c", Name: "SessionSpawn", Input: []byte(`{"description":"c","prompt":"do c","role":"child","run_in_background":false}`)},
			}}, nil
		}
		return text("parent done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	const runs = 20
	stuck := 0
	for i := 0; i < runs; i++ {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
		if err != nil {
			t.Fatal(err)
		}
		var cur *session.Session
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if cur, err = e.st.Session(ctx, s.ID); err == nil && roundsDone(cur) >= 1 && cur.Status != session.Running {
				break
			}
		}
		if cur != nil && roundsDone(cur) >= 1 && cur.Status != session.Running {
			continue
		}
		stuck++
		kids, _ := e.st.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
		for _, k := range kids {
			ins, _ := e.st.QueuedInputs(ctx, k.ID)
			t.Logf("run %d: child #%d %s, rounds started %d, done %d, queued inputs %d, has unit %v",
				i+1, k.ID, k.Status, k.Round, roundsDone(k), len(ins), e.h.unitOf(k.ID) != nil)
		}
	}
	if stuck > 0 {
		t.Fatalf("%d of %d runs got stuck", stuck, runs)
	}
}
