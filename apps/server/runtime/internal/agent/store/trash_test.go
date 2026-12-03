package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 回收站 (TrashIfIdle, Untrash): 移进回收站给整棵树记下同一个删除时间, 到期时间是它加上 TrashRetention; 子树里还有没停的会话不标 (ErrBusy),
// 子会话不能单独移 (找不到顶层会话); 已经在回收站里的保持原来的时间. 回收站里的会话缺省不列, 也不算进总数与按工作空间的数; Deleted 只列它们
// (新删的在前, DeletedBefore 只要那之前删的), WithDeleted 连同它们一起列. 回收站里的会话只读: 新输入被拒绝 (原因是 ReadOnlyTrashed),
// 定时不到点. 恢复去掉整棵树的删除时间, 一切照旧.
func TestTrashAndRestoreATree(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	db := st.db
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := db.ExecContext(ctx, query, args...); err != nil {
			t.Fatalf("%s: %v", query, err)
		}
	}
	mk := func(ws int64, parent *int64) int64 {
		t.Helper()
		s := &session.Session{WorkspaceID: ws, ParentSessionID: parent, Role: "agent", Status: session.Stopped}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s.ID
	}
	root := mk(7, nil)
	child := mk(7, &root)
	grandchild := mk(7, &child)
	other, kept := mk(8, nil), mk(7, nil)
	ids := func(f ListFilter) []int64 {
		t.Helper()
		list, err := st.Sessions(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		out := []int64{}
		for _, s := range list {
			out = append(out, s.ID)
		}
		return out
	}
	sorted := func(f ListFilter) []int64 {
		t.Helper()
		out := ids(f)
		slices.Sort(out)
		return out
	}

	exec(`UPDATE agent_sessions SET status = 'running' WHERE id = $1`, grandchild)
	if err := st.TrashIfIdle(ctx, root); !errors.Is(err, ErrBusy) {
		t.Fatalf("子树里还有没停的会话: %v", err)
	}
	exec(`UPDATE agent_sessions SET status = 'stopped' WHERE id = $1`, grandchild)
	if err := st.TrashIfIdle(ctx, child); !errors.Is(err, ErrNotFound) {
		t.Fatalf("子会话不能单独移进回收站: %v", err)
	}
	if got := len(ids(ListFilter{Deleted: true})); got != 0 {
		t.Fatalf("没移成的不在回收站里: %d", got)
	}
	if err := st.TrashIfIdle(ctx, root); err != nil {
		t.Fatal(err)
	}
	r, err := st.Session(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if r.DeletedAt == nil || r.ExpiresAt == nil || !r.ExpiresAt.Equal(r.DeletedAt.Add(TrashRetention)) || TrashRetention != 7*24*time.Hour {
		t.Fatalf("删除时间与到期时间 (7 天后): %v %v", r.DeletedAt, r.ExpiresAt)
	}
	for _, id := range []int64{child, grandchild} {
		s, err := st.Session(ctx, id)
		if err != nil || s.DeletedAt == nil || !s.DeletedAt.Equal(*r.DeletedAt) {
			t.Fatalf("子会话 %d 随顶层会话进回收站, 同一个时间: %+v %v", id, s, err)
		}
	}
	if err := st.TrashIfIdle(ctx, root); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.Session(ctx, root); !again.DeletedAt.Equal(*r.DeletedAt) {
		t.Fatalf("再移一次保持原来的删除时间: %v, 原来 %v", again.DeletedAt, r.DeletedAt)
	}

	if got, want := sorted(ListFilter{}), []int64{other, kept}; !slices.Equal(got, want) {
		t.Fatalf("缺省不列回收站里的: %v, 想要 %v", got, want)
	}
	if got := ids(ListFilter{WorkspaceID: 7, TopLevel: true}); !slices.Equal(got, []int64{kept}) {
		t.Fatalf("工作空间的会话栏不列回收站里的: %v", got)
	}
	if got := ids(ListFilter{RootSessionID: root}); len(got) != 0 {
		t.Fatalf("缺省连回收站里的树也不列: %v", got)
	}
	if got, want := ids(ListFilter{Deleted: true}), []int64{grandchild, child, root}; !slices.Equal(got, want) {
		t.Fatalf("只列回收站里的 (同一个删除时间按 id 倒排): %v, 想要 %v", got, want)
	}
	if got := ids(ListFilter{Deleted: true, TopLevel: true}); !slices.Equal(got, []int64{root}) {
		t.Fatalf("回收站里的顶层会话: %v", got)
	}
	if got := len(ids(ListFilter{WithDeleted: true})); got != 5 {
		t.Fatalf("连同回收站里的一起列: %d", got)
	}
	if got := ids(ListFilter{Deleted: true, TopLevel: true, DeletedBefore: r.DeletedAt.Add(-time.Second)}); len(got) != 0 {
		t.Fatalf("那之前删的还没有: %v", got)
	}
	if got := ids(ListFilter{Deleted: true, TopLevel: true, DeletedBefore: *r.DeletedAt}); !slices.Equal(got, []int64{root}) {
		t.Fatalf("恰好那时删的算: %v", got)
	}
	if n, err := st.CountSessions(ctx, ListFilter{}); err != nil || n != 2 {
		t.Fatalf("总数不算回收站里的: %d %v", n, err)
	}
	if n, err := st.CountSessions(ctx, ListFilter{Deleted: true, TopLevel: true}); err != nil || n != 1 {
		t.Fatalf("回收站里的顶层会话数: %d %v", n, err)
	}
	if counts, err := st.SessionCounts(ctx, ListFilter{}); err != nil || counts[7] != 1 || counts[8] != 1 {
		t.Fatalf("按工作空间数不算回收站里的: %v %v", counts, err)
	}

	for _, id := range []int64{root, grandchild} {
		res, err := st.EnqueueInputActiveWith(ctx, &session.Input{SessionID: id, Kind: session.InputUser, Text: "x"}, nil)
		if err != nil || res != RefusedReadOnly {
			t.Fatalf("回收站里的会话 %d 不接收输入: %v %v", id, res, err)
		}
		if why, err := st.ReadOnlyReason(ctx, id); err != nil || why != ReadOnlyTrashed {
			t.Fatalf("拒绝的原因: %q %v", why, err)
		}
	}
	if pending, err := st.QueuedInputs(ctx, root); err != nil || len(pending) > 0 {
		t.Fatalf("被拒绝的输入不落库: %v %v", pending, err)
	}
	due := time.Now().Add(-time.Minute)
	for id, ws := range map[int64]int64{root: 7, other: 8} {
		if err := st.CreateSchedule(ctx, &Schedule{SessionID: id, WorkspaceID: ws, Prompt: "到点", NextAt: due}, 20); err != nil {
			t.Fatal(err)
		}
	}
	dueFor := func() []int64 {
		t.Helper()
		list, err := st.DueSchedules(ctx, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, sc := range list {
			out = append(out, sc.SessionID)
		}
		slices.Sort(out)
		return out
	}
	if got := dueFor(); !slices.Equal(got, []int64{other}) {
		t.Fatalf("回收站里的会话的定时不到点: %v", got)
	}

	if err := st.Untrash(ctx, root); err != nil {
		t.Fatal(err)
	}
	if got := len(ids(ListFilter{Deleted: true})); got != 0 {
		t.Fatalf("恢复之后回收站空了: %d", got)
	}
	if got, want := sorted(ListFilter{WorkspaceID: 7}), []int64{root, child, grandchild, kept}; !slices.Equal(got, want) {
		t.Fatalf("恢复之后整棵树回到列表里: %v, 想要 %v", got, want)
	}
	if s, _ := st.Session(ctx, child); s.DeletedAt != nil || s.ExpiresAt != nil {
		t.Fatalf("子会话随顶层会话恢复: %+v", s)
	}
	if res, err := st.EnqueueInputActiveWith(ctx, &session.Input{SessionID: root, Kind: session.InputUser, Text: "x"}, nil); err != nil || res != Enqueued {
		t.Fatalf("恢复之后照常接收输入: %v %v", res, err)
	}
	if got := dueFor(); !slices.Equal(got, []int64{root, other}) {
		t.Fatalf("恢复之后定时照常到点: %v", got)
	}
}

// 回收站里的会话不进工作空间动态: 每天的轮数, 最近结束的轮, 每个工作空间最近动过的会话都不算它们; 恢复之后照算.
func TestTrashedSessionsLeaveTheActivity(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	db := st.db
	s := &session.Session{WorkspaceID: 7, Role: "agent", Status: session.Stopped}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO agent_messages (session_id, seq, round, role, kind, parts) VALUES
($1, 0, 1, 'user', 'input', '[{"type":"text","text":"核对"}]'), ($1, 1, 1, 'assistant', '', '[{"type":"text","text":"好了"}]')`, s.ID); err != nil {
		t.Fatal(err)
	}
	putRounds(t, db, s.ID, session.Stopped, "natural")
	seen := func() (rounds, finished, latest int) {
		t.Helper()
		a, err := st.Activity(ctx, ActivityQuery{Days: 1, Limit: 10})
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range a.ByWorkspace {
			for _, n := range w.Rounds {
				rounds += n
			}
		}
		return rounds, len(a.Rounds), len(a.Latest)
	}
	if r, f, l := seen(); r != 1 || f != 1 || l != 1 {
		t.Fatalf("前提: 轮数 %d, 结束的轮 %d, 最近动过的会话 %d", r, f, l)
	}
	if err := st.TrashIfIdle(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if r, f, l := seen(); r != 0 || f != 0 || l != 0 {
		t.Fatalf("回收站里的会话不算: 轮数 %d, 结束的轮 %d, 最近动过的会话 %d", r, f, l)
	}
	if err := st.Untrash(ctx, s.ID); err != nil {
		t.Fatal(err)
	}
	if r, f, l := seen(); r != 1 || f != 1 || l != 1 {
		t.Fatalf("恢复之后照算: 轮数 %d, 结束的轮 %d, 最近动过的会话 %d", r, f, l)
	}
}
