package store

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store/storetest"
)

// 控制台用的数据: 单会话的模型, 用量记录, 当前上下文, 排队的输入, 按用户最后一次输入排序的会话列表.

func testDB(t *testing.T) *sql.DB {
	t.Helper()
	return storetest.Open(t)
}

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(context.Background(), testDB(t))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestSetSessionModelChangesAndClearsTheModel(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s := &session.Session{WorkspaceID: 1, Role: "agent", Model: "m-create"}
	if err := st.CreateSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Session(ctx, s.ID); got.Model != "m-create" {
		t.Fatalf("创建时给的模型: %q", got.Model)
	}
	if err := st.SetSessionModel(ctx, s.ID, "m2"); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Session(ctx, s.ID); got.Model != "m2" {
		t.Fatalf("换模型: %q", got.Model)
	}
	if err := st.SetSessionModel(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.Session(ctx, s.ID); got.Model != "" {
		t.Fatalf("空串恢复默认: %q", got.Model)
	}
	if err := st.SetSessionModel(ctx, 999999, "m"); err != ErrNotFound {
		t.Fatalf("会话不存在: %v", err)
	}
}

func TestUsageIsRecordedAggregatedAndOutlivesTheSession(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s1 := &session.Session{WorkspaceID: 1, Role: "agent", Title: "第一个"}
	s2 := &session.Session{WorkspaceID: 2, Role: "plug:worker"}
	for _, s := range []*session.Session{s1, s2} {
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	rec := func(s *session.Session, model, kind string, in, out, cr, cw, rs int) {
		t.Helper()
		if err := st.RecordUsage(ctx, Usage{SessionID: s.ID, WorkspaceID: s.WorkspaceID, Role: s.Role, Model: model, Kind: kind,
			Input: in, Output: out, CacheRead: cr, CacheWrite: cw, Reasoning: rs}); err != nil {
			t.Fatal(err)
		}
	}
	rec(s1, "m1", "turn", 100, 10, 40, 5, 2)
	rec(s1, "m1", "", 50, 5, 0, 0, 0) // 种类缺省是 turn
	rec(s1, "m2", "compaction", 30, 3, 0, 0, 0)
	rec(s2, "m1", "turn", 7, 1, 0, 0, 0)

	u, err := st.SessionUsage(ctx, s1.ID)
	if err != nil || u.Input != 180 || u.Output != 18 || u.CacheRead != 40 || u.CacheWrite != 5 || u.Reasoning != 2 {
		t.Fatalf("会话 1 累计: %+v %v", u, err)
	}
	if n, _ := st.SessionRequests(ctx, s1.ID); n != 3 {
		t.Fatalf("模型调用次数: %d", n)
	}
	if u, _ := st.SessionUsage(ctx, 424242); u.Input != 0 {
		t.Fatalf("没有用量的会话: %+v", u)
	}

	all, err := st.UsageAggregates(ctx, UsageQuery{From: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	var total, requests int
	days := map[string]bool{}
	for _, a := range all {
		total += a.Input
		requests += a.Requests
		days[a.Bucket] = true
	}
	if total != 187 || requests != 4 || len(days) != 1 {
		t.Fatalf("汇总: input %d, 调用 %d, 天 %v (%+v)", total, requests, days, all)
	}
	for day := range days {
		if _, err := time.Parse("2006-01-02", day); err != nil {
			t.Fatalf("按天分桶的格式: %q", day)
		}
	}
	hourly, _ := st.UsageAggregates(ctx, UsageQuery{From: time.Unix(0, 0), Bucket: "hour", TimeZone: "Asia/Shanghai"})
	for _, a := range hourly {
		if _, err := time.Parse("2006-01-02 15:00", a.Bucket); err != nil {
			t.Fatalf("按小时分桶的格式: %q", a.Bucket)
		}
	}
	for name, q := range map[string]UsageQuery{
		"工作空间": {WorkspaceID: 2},
		"会话":   {SessionID: s2.ID},
		"Role": {Role: "plug:worker"},
	} {
		q.From = time.Unix(0, 0)
		got, _ := st.UsageAggregates(ctx, q)
		if len(got) != 1 || got[0].SessionID != s2.ID || got[0].Role != "plug:worker" || got[0].Input != 7 {
			t.Errorf("按%s过滤: %+v", name, got)
		}
	}
	if future, _ := st.UsageAggregates(ctx, UsageQuery{From: time.Now().Add(time.Hour)}); len(future) != 0 {
		t.Fatalf("起点在将来: %+v", future)
	}

	// 用量不随会话删除.
	if _, err := st.q.ExecContext(ctx, `DELETE FROM agent_sessions WHERE id=$1`, s1.ID); err != nil {
		t.Fatal(err)
	}
	if u, _ := st.SessionUsage(ctx, s1.ID); u.Input != 180 {
		t.Fatalf("会话删了, 用量还在: %+v", u)
	}
	if got, err := st.SessionsByID(ctx, []int64{s1.ID, s2.ID}); err != nil || len(got) != 1 || got[s2.ID] == nil {
		t.Fatalf("已经删掉的会话不在结果里: %v %v", got, err)
	}
}

// CutInInputs 只把这个会话里还排着, 等这一轮结束的输入改成插队, 先后不变, 重复调用不改什么; 已处理的输入不动.
// QueuedInputs 按到达顺序列出排着的输入, 已处理的不列.
func TestCutInInputsKeepsScopeOrderAndProcessedMessages(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	s, other := &session.Session{WorkspaceID: 7, Role: "agent"}, &session.Session{WorkspaceID: 8, Role: "agent"}
	for _, item := range []*session.Session{s, other} {
		if err := st.CreateSession(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	inputs := []*session.Input{
		{SessionID: s.ID, Kind: session.InputUser, Text: "first", NextRound: true},
		{SessionID: s.ID, Kind: session.InputUser, Text: "second", NextRound: true},
		{SessionID: s.ID, Kind: session.InputUser, Text: "processed", NextRound: true},
		{SessionID: other.ID, Kind: session.InputUser, Text: "other", NextRound: true},
	}
	for _, input := range inputs {
		if err := st.EnqueueInput(ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.MarkInputProcessed(ctx, inputs[2].ID); err != nil {
		t.Fatal(err)
	}
	if n, err := st.CutInInputs(ctx, s.ID); err != nil || n != 2 {
		t.Fatalf("cut in count: %d %v", n, err)
	}
	if n, err := st.CutInInputs(ctx, s.ID); err != nil || n != 0 {
		t.Fatalf("repeat must be a no-op: %d %v", n, err)
	}
	queued, err := st.QueuedInputs(ctx, s.ID)
	if err != nil || len(queued) != 2 || queued[0].Text != "first" || queued[1].Text != "second" || queued[0].NextRound || queued[1].NextRound {
		t.Fatalf("queue order or delivery mode: %+v %v", queued, err)
	}
	for _, input := range inputs[2:] {
		var nextRound bool
		if err := st.q.QueryRowContext(ctx, `SELECT next_round FROM agent_inputs WHERE id=$1`, input.ID).Scan(&nextRound); err != nil || !nextRound {
			t.Fatalf("unrelated input %s changed: %v", input.Text, err)
		}
	}
}

// IDs 圈出一批会话 (入口层按 Automator 的置顶圈的): nil 不限, 空切片一个都不列; 总数照同一组条件算.
func TestSessionsCanBeLimitedToGivenIDs(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	var ids []int64
	for _, title := range []string{"a", "b", "c"} {
		s := &session.Session{WorkspaceID: 1, Role: "agent", Title: title}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, s.ID)
	}
	for _, c := range []struct {
		ids  []int64
		want int
	}{{nil, 3}, {[]int64{ids[1]}, 1}, {[]int64{ids[0], ids[2]}, 2}, {[]int64{}, 0}} {
		f := ListFilter{WorkspaceID: 1, TopLevel: true, IDs: c.ids}
		list, err := st.Sessions(ctx, f)
		if err != nil {
			t.Fatal(err)
		}
		n, err := st.CountSessions(ctx, f)
		if err != nil || len(list) != c.want || n != c.want {
			t.Fatalf("IDs %v: 列出 %d 个, 总数 %d (%v), 想要 %d", c.ids, len(list), n, err, c.want)
		}
		for _, s := range list {
			if c.ids != nil && !slices.Contains(c.ids, s.ID) {
				t.Fatalf("IDs %v: 列出了圈外的会话 #%d", c.ids, s.ID)
			}
		}
	}
}

// 会话列表可以按用户最后一次发输入的时间排: 只有用户的输入算数 (Automator 的输入不挪动位置), 没发过的按创建时间.
func TestSessionsCanBeOrderedByTheUsersLastInput(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	mk := func(title string) *session.Session {
		s := &session.Session{WorkspaceID: 1, Role: "agent", Title: title}
		if err := st.CreateSession(ctx, s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := mk("a"), mk("b")
	mk("c")
	for _, in := range []*session.Input{
		{SessionID: a.ID, Kind: session.InputUser, Text: "回到 a"},
		{SessionID: b.ID, Kind: session.InputExternal, Sender: "automator", Text: "Automator 推了 b"},
	} {
		if err := st.EnqueueInput(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.Sessions(ctx, ListFilter{WorkspaceID: 1, TopLevel: true, ByUserInput: true})
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range list {
		order = append(order, s.Title)
	}
	if strings.Join(order, ",") != "a,c,b" {
		t.Fatalf("用户刚发过输入的在前, Automator 的输入不算: %v", order)
	}
	if got, _ := st.Session(ctx, b.ID); got.UserInputAt != nil {
		t.Fatalf("Automator 的输入不记成用户的输入: %v", got.UserInputAt)
	}
	if got, _ := st.Session(ctx, a.ID); got.UserInputAt == nil {
		t.Fatal("用户的输入要记下时间")
	}
}
