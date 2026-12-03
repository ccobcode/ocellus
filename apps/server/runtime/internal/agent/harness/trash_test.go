package harness

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 回收站 (Trash, Restore): 移进回收站先 stop 整棵子树 (SubagentStop 照常触发), 再给整棵树记下删除时间, 数据都留着; 按 id 照常可读,
// 默认的列表里没有; 回收站里的会话只读, 输入被拒绝并说明原因; 再移一次什么也不改. 子会话不能单独移进或恢复. 恢复回到删除前的样子,
// 照常接收输入; 彻底删除 (Delete) 对回收站里的会话照常.
func TestTrashStopsTheTreeAndRestoreBringsItBack(t *testing.T) {
	db := openDB(t)
	started := make(chan struct{})
	var once sync.Once
	bp := &roleBlocking{blockRole: "child", started: started, once: &once, inner: parentScript("bg")}
	e, _ := newEnvFull(t, db, bp, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	waitCh(t, started)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: s.ID})
	if len(kids) != 1 || kids[0].Status != session.Running {
		t.Fatalf("前提: 子会话在跑: %+v", derefAll(kids))
	}
	child := kids[0].ID

	if err := e.h.Trash(ctx, child); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不单独移进回收站: %v", err)
	}
	if err := e.h.Trash(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if k := e.eventKinds(t, 0); count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("移进回收站前先 stop 子树: %v", k)
	}
	top := mustSession(t, e, s.ID)
	for _, id := range []int64{s.ID, child} {
		cur := mustSession(t, e, id)
		if cur.Status != session.Stopped || cur.DeletedAt == nil || !cur.DeletedAt.Equal(*top.DeletedAt) || cur.ExpiresAt == nil {
			t.Fatalf("会话 %d 停下, 和顶层会话一起进了回收站: %+v", id, cur)
		}
	}
	if list, _ := e.h.Sessions(ctx, store.ListFilter{WorkspaceID: 1}); len(list) != 0 {
		t.Fatalf("默认的列表里没有回收站里的会话: %+v", derefAll(list))
	}
	if err := e.h.Trash(ctx, s.ID); err != nil || !mustSession(t, e, s.ID).DeletedAt.Equal(*top.DeletedAt) {
		t.Fatalf("再移一次什么也不改: %v", err)
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "还在吗"}); !errors.Is(err, ErrReadOnly) || !strings.Contains(err.Error(), store.ReadOnlyTrashed) {
		t.Fatalf("回收站里的会话不接收输入, 说明原因: %v", err)
	}

	if err := e.h.Restore(ctx, child); !errors.Is(err, ErrNotTopLevel) {
		t.Fatalf("子会话不单独恢复: %v", err)
	}
	if err := e.h.Restore(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{s.ID, child} {
		if cur := mustSession(t, e, id); cur.DeletedAt != nil || cur.ExpiresAt != nil {
			t.Fatalf("会话 %d 随顶层会话恢复: %+v", id, cur)
		}
	}
	if list, _ := e.h.Sessions(ctx, store.ListFilter{WorkspaceID: 1}); len(list) != 2 {
		t.Fatalf("恢复之后回到列表里: %+v", derefAll(list))
	}
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "接着做"}); err != nil {
		t.Fatalf("恢复之后照常接收输入: %v", err)
	}
	e.waitRoundsDone(t, s.ID, 2)

	if err := e.h.Trash(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Delete(ctx, s.ID); err != nil {
		t.Fatalf("回收站里的会话照常彻底删除: %v", err)
	}
	for _, id := range []int64{s.ID, child} {
		if _, err := e.h.Session(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("会话 %d 已彻底删除: %v", id, err)
		}
	}
}

// 移进回收站与彻底删除的命令在 stop 之前记在会话行上: 做完时清掉; 进程在做完之前退出的, 重启矫正续做完.
func TestARemovalLeftBeforeARestartIsFinishedAfterIt(t *testing.T) {
	db := openDB(t)
	e, cat := newEnvFull(t, db, okModel("done"), Config{}, nil, mkRole("worker"))
	ctx := context.Background()
	create := func() int64 {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 7, Role: "worker"})
		if err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	done, trash, purge := create(), create(), create()
	if err := e.h.Trash(ctx, done); err != nil {
		t.Fatal(err)
	}
	if pending, err := e.st.PendingRemovals(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("a finished trash leaves no removal behind: %v %v", pending, err)
	}
	// 进程在记下命令之后, 做完之前退出
	if err := e.st.MarkRemoval(ctx, trash, store.RemovalTrash); err != nil {
		t.Fatal(err)
	}
	if err := e.st.MarkRemoval(ctx, purge, store.RemovalDelete); err != nil {
		t.Fatal(err)
	}
	e = restart(t, e, cat, okModel("done"), nil)
	waitFor(t, "the removals are finished after the restart", func() bool {
		s, err := e.st.Session(ctx, trash)
		_, gone := e.st.Session(ctx, purge)
		return err == nil && s.DeletedAt != nil && errors.Is(gone, store.ErrNotFound)
	})
	if pending, err := e.st.PendingRemovals(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("no removal is left: %v %v", pending, err)
	}
}
