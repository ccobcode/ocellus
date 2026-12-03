package automator_test

import (
	"context"
	"database/sql"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

// 领域事件由宿主在数据变更成功之后同步交给引擎 (OnDomainEvent, 没有持久化): 有规则订阅的写进事件表, 引擎和别的事件一样逐条处理; 没人订阅的不写.
// 按 workspace_id 投给这个工作空间里订阅它的 Automator 开着的开关.

func eventCount(t *testing.T, db *sql.DB, kind string) int {
	t.Helper()
	return countRows(t, db, `SELECT count(*) FROM agent_events WHERE source='domain' AND kind=$1`, kind)
}

func TestAPublishedDomainEventIsWrittenToTheEventTableAndTriggersItsRule(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	gate, entered := make(chan struct{}), make(chan struct{}, 4)
	var once sync.Once
	release := func() { once.Do(func() { close(gate) }) }
	var mu sync.Mutex
	var got []int64
	p := probe{name: "dp", rules: []automator.Rule{{Name: "r", On: automator.OnDomain("t.wanted"),
		Do: func(ctx context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var in struct{ N int64 }
			_ = ev.Decode(&in)
			mu.Lock()
			got = append(got, in.N*100+s.Team().WorkspaceID)
			mu.Unlock()
			entered <- struct{}{}
			select { // 卡住, 让事件在表里留着可数
			case <-gate:
			case <-ctx.Done():
			}
			return nil, nil
		}}}}
	h, eng := start(t, st, p)
	defer func() { release(); eng.Shutdown(ctx); h.Close(ctx) }()
	ensureTeam(t, eng, 7, "dp:flow")

	eng.Ingest("t.other", map[string]int64{"workspace_id": 7}) // 没人订阅: 不写
	eng.Ingest("t.wanted", map[string]int64{"N": 2, "workspace_id": 9})
	eng.Ingest("t.wanted", map[string]int64{"N": 3, "workspace_id": 7})
	waitCh(t, entered)
	if o, w := eventCount(t, db, "t.other"), eventCount(t, db, "t.wanted"); o != 0 || w != 1 {
		t.Fatalf("只有订阅的进事件表, 处理完才删: other=%d wanted=%d", o, w)
	}
	release()
	waitFor(t, "处理完, 事件表清空", func() bool { return pendingEvents(t, db) == 0 })
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0] != 307 {
		t.Fatalf("只投给存在团队的工作空间 7: %v", got)
	}
}

// sessionPurged 是装配根彻底删除会话时写的 session.purged (同 agent.SessionPurged).
type sessionPurged struct {
	WorkspaceID int64 `json:"workspace_id"`
	SessionID   int64 `json:"session_id"`
}

func (sessionPurged) EventKind() string { return "session.purged" }

// session.purged 由装配根在删除会话的事务里经 EmitDomain 写, 带着已经删掉的会话的 session_id, 照样按 workspace_id 投给这个工作空间里
// 订阅它的 Automator 开着的开关.
func TestSessionPurgedGoesToTheSwitchesOfItsWorkspace(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	type seen struct {
		Workspace int64
		Payload   sessionPurged
	}
	var mu sync.Mutex
	var got []seen
	p := probe{name: "sp", rules: []automator.Rule{{Name: "drop", On: automator.OnDomain("session.purged"),
		Do: func(_ context.Context, s *automator.Scope, ev automator.Event) ([]automator.Action, error) {
			var in sessionPurged
			if err := ev.Decode(&in); err != nil {
				return nil, err
			}
			mu.Lock()
			got = append(got, seen{s.Team().WorkspaceID, in})
			mu.Unlock()
			return nil, nil
		}}}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	ensureTeam(t, eng, 7, "sp:flow")

	for _, ev := range []sessionPurged{{WorkspaceID: 9, SessionID: 42}, {WorkspaceID: 7, SessionID: 43}} {
		if err := st.InTx(ctx, func(tx *store.Tx) error { return eng.EmitDomain(ctx, tx.Store, ev) }); err != nil {
			t.Fatal(err)
		}
	}
	waitFor(t, "处理完", func() bool { return pendingEvents(t, db) == 0 })
	mu.Lock()
	defer mu.Unlock()
	if want := (seen{7, sessionPurged{WorkspaceID: 7, SessionID: 43}}); len(got) != 1 || got[0] != want {
		t.Fatalf("只投给存在团队的工作空间 7: %+v", got)
	}
}

// workspace.deleted 在删除团队之前投递 (工作空间里没有团队也投), 带着团队名下的会话; 规则返回的动作不执行;
// 投递完, 这个工作空间的团队连同会话归属一起删掉, 别的工作空间不受影响.
func TestWorkspaceDeletedReachesTheAutomatorBeforeItsSwitchGoes(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	type seen struct {
		Workspace int64
		Sessions  int
	}
	var mu sync.Mutex
	var deliveries []seen
	p := probe{name: "wd", rules: []automator.Rule{
		{Name: "begin", On: automator.OnWake(), Do: actions(automator.Action{Type: automator.ActionStartSession, Label: "w", Role: "wd:worker", Input: "go"})},
		{Name: "drop", On: automator.OnDomain(event.KindWorkspaceDeleted), Do: func(ctx context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			list, err := s.Sessions(ctx)
			if err != nil {
				return nil, err
			}
			mu.Lock()
			deliveries = append(deliveries, seen{s.Team().WorkspaceID, len(list)})
			mu.Unlock()
			return []automator.Action{{Type: automator.ActionStartSession, Label: "late", Role: "wd:worker", Input: "不该建"}}, nil
		}},
	}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	sw7 := turnOn(t, eng, 7, "wd:flow")
	sw8 := turnOn(t, eng, 8, "wd:flow")
	waitFor(t, "两个团队各建了会话", func() bool {
		return labelSession(t, st, sw7.ID, "w") > 0 && labelSession(t, st, sw8.ID, "w") > 0
	})
	ensureTeam(t, eng, 10, "wd:flow") // 别的工作空间

	for _, ws := range []int64{7, 8, 9} {
		eng.OnDomainEvent(event.WorkspaceDeleted{WorkspaceID: ws})
	}
	waitFor(t, "三条都投递了", func() bool { mu.Lock(); defer mu.Unlock(); return len(deliveries) == 3 })
	waitFor(t, "处理完", func() bool { return pendingEvents(t, db) == 0 })
	mu.Lock()
	want := []seen{{7, 1}, {8, 1}, {9, 0}}
	for i := range want {
		if deliveries[i] != want[i] {
			mu.Unlock()
			t.Fatalf("投递 = %+v, 想要 %+v", deliveries, want)
		}
	}
	mu.Unlock()
	if n := countRows(t, db, `SELECT count(*) FROM agent_teams WHERE workspace_id IN (7, 8, 9)`); n != 0 {
		t.Fatalf("投递完删掉团队: 还剩 %d 个", n)
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_team_sessions WHERE team_id IN ($1, $2)`, sw7.ID, sw8.ID); n != 0 {
		t.Fatalf("会话归属随团队删掉: 还剩 %d 条", n)
	}
	if n := countRows(t, db, `SELECT count(*) FROM agent_teams WHERE workspace_id = 10`); n != 1 {
		t.Fatalf("别的工作空间的团队不受影响: %d", n)
	}
	if n, _ := countRole(h, "wd:worker"); n != 1 {
		t.Fatalf("workspace.deleted 返回的动作不执行 (工作空间 7 只有唤醒时建的那一个): %d", n)
	}
}

// 没有 Automator 订阅 workspace.deleted 时它也进事件表: 引擎处理它时删掉这个工作空间的团队.
func TestWorkspaceDeletedDropsTheSwitchesWithoutSubscribers(t *testing.T) {
	st, db, ctx := setup(t), rawDB(t), context.Background()
	var on atomic.Int32
	p := probe{name: "ns", rules: []automator.Rule{{Name: "begin", On: automator.OnWake(),
		Do: counting(&on)}}}
	h, eng := start(t, st, p)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	turnOn(t, eng, 7, "ns:flow")
	waitFor(t, "唤醒事件投递了", func() bool { return on.Load() == 1 })
	eng.OnDomainEvent(event.WorkspaceDeleted{WorkspaceID: 7})
	waitFor(t, "团队删掉了", func() bool {
		return countRows(t, db, `SELECT count(*) FROM agent_teams WHERE workspace_id = 7`) == 0 && pendingEvents(t, db) == 0
	})
	// 通知漏了 (启动时对照事实): 工作空间还有团队, 又没有排着的 workspace.deleted 时补写一条, 排着的不重复写.
	ensureTeam(t, eng, 8, "ns:flow")
	eng.Shutdown(ctx)
	if err := eng.ForgetWorkspace(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if err := eng.ForgetWorkspace(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if err := eng.ForgetWorkspace(ctx, 9); err != nil { // 没有开关: 不写
		t.Fatal(err)
	}
	if n := eventCount(t, db, event.KindWorkspaceDeleted); n != 1 {
		t.Fatalf("只补写一条: %d", n)
	}
}
