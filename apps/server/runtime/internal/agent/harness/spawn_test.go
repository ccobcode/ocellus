package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
)

// 给只读的子会话 SendMessage, 消息没入队, 工具不能回"已发送": 返回错误, 说明只读和原因.
func TestSendMessageToAReadOnlyChildReportsItAndDoesNotSayItWasSent(t *testing.T) {
	db := openDB(t)
	var childID atomic.Int64
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("m1", "SendMessage", `{"to":"`+strconv.FormatInt(childID.Load(), 10)+`","message":"hi"}`), nil
		}
		return text("noted"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	childID.Store(child.ID)
	if err := e.st.SyncReadOnly(ctx, map[int64]string{child.ID: "编排 x:y 已不存在"}, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := e.h.Send(ctx, p.ID, SendParams{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, p.ID, 1)
	h := e.historyText(t, p.ID)
	if strings.Contains(h, "已发送给子会话") || !strings.Contains(h, "read-only") || !strings.Contains(h, "编排 x:y 已不存在") {
		t.Fatalf("没有入队, 工具要报只读并说明原因, 不能回已发送:\n%s", h)
	}
	if q, _ := e.st.QueuedInputs(ctx, child.ID); len(q) > 0 {
		t.Fatal("消息不该入队")
	}
}

// 父会话只在子树全停之后进入已停止. 两个 stop 同时停同一棵树, 先行方停子会话时写库失败: 后到的一方不能越过它去停父会话.
func TestAParentIsNeverStoppedBeforeItsChildEvenWhenTheFirstStopperFails(t *testing.T) {
	defer func(old backoff.Policy) { untilDone = old }(untilDone)
	untilDone = backoff.Policy{Initial: time.Millisecond, Max: time.Millisecond}
	db, faults := openFaultDB(t)
	cStarted := make(chan struct{}, 1)
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "parent" && step == 0:
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow"}`), nil
		case r == "parent":
			return text("spawned"), nil
		}
		select {
		case cStarted <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return loop.Reply{}, ctx.Err()
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, cStarted)
	e.waitRoundsDone(t, p.ID, 1)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	c := kids[0].ID
	faults.fail("SET stop_kind='' WHERE", 1) // 第一次收尾 (C 的) 失败
	hold, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.h.seams.beforeStopTx = func(id int64) {
		if id == c {
			once.Do(func() { close(hold); <-release })
		}
	}
	errs := make(chan error, 2)
	go func() { errs <- e.h.Stop(ctx, p.ID) }()
	waitCh(t, hold)
	go func() { errs <- e.h.Stop(ctx, p.ID) }() // 后到的: 在 C 上排队
	time.Sleep(200 * time.Millisecond)
	close(release)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []int64{p.ID, c} {
		if cur := mustSession(t, e, id); cur.Status != session.Stopped || cur.Stopping() {
			t.Fatalf("会话 %d 应已停止: %+v", id, cur)
		}
	}
	var idC, idP int64
	if err := db.QueryRow(`SELECT id FROM agent_events WHERE payload->>'agent_id'=$1::bigint::text AND kind='SubagentStop' ORDER BY id DESC LIMIT 1`, c).Scan(&idC); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRow(`SELECT id FROM agent_events WHERE session_id=$1 AND kind='Stop' ORDER BY id DESC LIMIT 1`, p.ID).Scan(&idP); err != nil {
		t.Fatal(err)
	}
	if idC > idP {
		t.Fatalf("自下而上: 子会话的 SubagentStop (seq %d) 要先于父会话的 Stop (seq %d)", idC, idP)
	}
}

// 收尾也有兜底 —— 子会话还没停时父会话不能置为已停止 (FinishStop 拒绝), 子会话停了之后才行.
func TestFinishStopRefusesWhileAChildIsNotStopped(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Running}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	putInRound(t, db, p.ID, 1, 0, session.PhaseRunning, `stop_kind='stop', stop_reason='stop'`)
	if _, err := inTx(e.st, func(tx *store.Tx) (*session.Session, error) { s, _, err := tx.FinishStop(ctx, p.ID); return s, err }); err != store.ErrSubtreeActive {
		t.Fatalf("子会话没停, 父会话不能置为已停止: %v", err)
	}
	if cur := mustSession(t, e, p.ID); cur.Status != session.Running {
		t.Fatalf("父会话不该被改: %+v", cur)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status='stopped' WHERE id=$1`, child.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := inTx(e.st, func(tx *store.Tx) (*session.Session, error) { s, _, err := tx.FinishStop(ctx, p.ID); return s, err }); err != nil {
		t.Fatalf("子会话停了之后可以: %v", err)
	}
	if _, err := inTx(e.st, func(tx *store.Tx) (*session.Session, error) { s, _, err := tx.FinishStop(ctx, 999999); return s, err }); err != store.ErrNotFound {
		t.Fatalf("没有这个会话仍是 ErrNotFound: %v", err)
	}
}

// 子会话上记下派生它的那次 SessionSpawn 调用的 tool_use_id, 会话接口 (JSON) 里返回 —— 调用方把父会话历史里的 SessionSpawn 调用和子会话对上,
// 不必从工具结果的文本里解析. 顶层会话没有.
func TestChildSessionCarriesTheToolUseIDOfTheCallThatSpawnedIt(t *testing.T) {
	db := openDB(t)
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "parent" && step == 0 {
			return call("toolu_agent_7", "SessionSpawn", `{"description":"d","prompt":"p","role":"kid"}`), nil
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(kid)"), mkRole("kid"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	e.waitRoundsDone(t, p.ID, 1)
	waitFor(t, "子会话建出来", func() bool {
		kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
		return len(kids) == 1
	})
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	raw, err := json.Marshal(kids[0])
	if err != nil {
		t.Fatal(err)
	}
	// 工具调用的 id 由 Ocellus 生成 (供应商给的 toolu_agent_7 存在 provider_id 里): 子会话带着的是派生它的那次调用在父会话历史里的 id.
	msgs, _ := e.h.History(ctx, p.ID, -1, 100)
	var callID, providerID string
	for _, m := range msgs {
		var parts []loop.Part
		_ = json.Unmarshal(m.Parts, &parts)
		for _, part := range parts {
			if part.Type == "tool_call" && part.Name == "SessionSpawn" {
				callID, providerID = part.ToolUseID, part.ProviderID
			}
		}
	}
	if callID == "" || providerID != "toolu_agent_7" || kids[0].ParentToolUseID != callID || !strings.Contains(string(raw), `"parent_tool_use_id":"`+callID+`"`) {
		t.Fatalf("子会话应带着派生它的调用的 tool_use_id (%q, 供应商给的 %q): %s", callID, providerID, raw)
	}
	top, _ := json.Marshal(mustSession(t, e, p.ID))
	if strings.Contains(string(top), "parent_tool_use_id") {
		t.Fatalf("顶层会话没有: %s", top)
	}
}

// 工具调用 id 一律由 Ocellus 生成 (会话内唯一, 与供应商给的分开存); 发回供应商的请求里用供应商的 id, 调用与结果仍成对.
// 供应商复用 id (如 call_0) 或不给 id 时, Ocellus 的 id 照样互不相同.
func TestToolUseIDsAreGeneratedByOcellusAndMappedBackForTheProvider(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var seen []loop.Request
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		seen = append(seen, req)
		mu.Unlock()
		switch step {
		case 0:
			return call("call_0", "Read", `{"file_path":"/a"}`), nil // 供应商给的 id
		case 1:
			return call("call_0", "Read", `{"file_path":"/b"}`), nil // 供应商跨轮复用
		case 2:
			return call("", "Read", `{"file_path":"/c"}`), nil // 供应商没给 id
		}
		return text("done"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat", "Read"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	msgs, err := e.h.History(ctx, s.ID, -1, 100)
	if err != nil {
		t.Fatal(err)
	}
	var order, providers []string
	results := map[string]int{}
	for _, msg := range msgs {
		var parts []loop.Part
		_ = json.Unmarshal(msg.Parts, &parts)
		for _, p := range parts {
			switch p.Type {
			case "tool_call":
				order = append(order, p.ToolUseID)
				providers = append(providers, p.ProviderID)
			case "tool_result":
				results[p.ToolUseID]++
			}
		}
	}
	if len(order) != 3 || order[0] == order[1] || order[1] == order[2] || order[0] == order[2] {
		t.Fatalf("三次调用的 id 互不相同: %v", order)
	}
	for _, id := range order {
		if !strings.HasPrefix(id, "toolu_ocellus_") || results[id] != 1 {
			t.Fatalf("id 由 Agent 生成, 每个调用恰好一份结果: %q %v", id, results)
		}
	}
	if fmt.Sprint(providers) != "[call_0 call_0 ]" {
		t.Fatalf("供应商给的 id 分开存 (没给的为空): %q", providers)
	}
	// 发回供应商的请求: 调用用供应商的 id (没给的用 Ocellus 的), 结果跟着映射, 成对.
	mu.Lock()
	defer mu.Unlock()
	last := seen[len(seen)-1]
	var sentCalls, sentResults []string
	for _, msg := range last.Messages {
		for _, p := range msg.Parts {
			switch p.Type {
			case "tool_call":
				sentCalls = append(sentCalls, p.ToolUseID)
			case "tool_result":
				sentResults = append(sentResults, p.ToolUseID)
			}
		}
	}
	if len(sentCalls) != 3 || sentCalls[0] != "call_0" || sentCalls[1] != "call_0" || sentCalls[2] != order[2] || fmt.Sprint(sentResults) != fmt.Sprint(sentCalls) {
		t.Fatalf("发回供应商用它自己的 id, 调用与结果成对: 调用 %v 结果 %v", sentCalls, sentResults)
	}
}

// FinishStop 的守卫和 liveChild 同一个"没停"的定义: 状态已是 stopped 但还标着停止中的子会话也算没停.
func TestFinishStopGuardCountsAChildThatIsStillMarkedStopping(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	kid := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, kid); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET stop_kind='stop' WHERE id=$1`, kid.ID); err != nil { // 已停止却还标着停止中
		t.Fatal(err)
	}
	putInRound(t, db, p.ID, 1, 0, session.PhaseRunning, `stop_kind='stop', stop_reason='stop'`)
	if _, err := inTx(e.st, func(tx *store.Tx) (*session.Session, error) { s, _, err := tx.FinishStop(ctx, p.ID); return s, err }); !errors.Is(err, store.ErrSubtreeActive) {
		t.Fatalf("子会话还标着停止中, 父会话不能先停: %v", err)
	}
}

// 迟到的派生 (调用在 stop 之后才执行到) 不能让停掉的树重新活过来.
func TestSpawnRefusedOnceTheParentRoundIsOver(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"}) // 已停止: 没有进行中的轮
	cr, _ := e.h.catalog.Role("child")
	if _, err := e.h.spawn(&sessionEnv{h: e.h, s: p}, cr, "late", spawnInput{Prompt: "p"}); !errors.Is(err, store.ErrStopping) {
		t.Fatalf("父会话没有进行中的轮, 不该再派生: %v", err)
	}
	if kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID}); len(kids) != 0 {
		t.Fatalf("不该留下子会话: %+v", derefAll(kids))
	}
}

// SessionSpawn 不受工具超时约束: 派生本身比工具超时慢 (SubagentStart hook 慢), 子会话也不能变成"已建好却永远没人叫醒".
func TestSessionSpawnIsNotBoundByTheToolTimeout(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, &scriptModel{handler: parentScript("wait")}, Config{DefaultToolTimeout: 150 * time.Millisecond}, nil,
		mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	e.h.RegisterHook(hook.Hook{Name: "slow", Event: hook.SubagentStart, Handle: func(context.Context, hook.Input) (hook.Output, error) {
		time.Sleep(500 * time.Millisecond)
		return hook.Output{}, nil
	}})
	s, _ := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	got := e.waitRoundsDone(t, s.ID, 1)
	if got.EndReason != "natural" || !strings.Contains(e.reply(got), "child result") || strings.Contains(e.historyText(t, s.ID), "执行超时") {
		t.Fatalf("SessionSpawn 调用不该被工具超时打断: %+v\n%s", got, e.historyText(t, s.ID))
	}
}

// 父会话在 stop 期间 SendMessage: 祖先正在停止, 不能让已经停下的子会话复活.
func TestSendMessageIsRefusedWhileAnAncestorIsStopping(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_sessions SET status='running' WHERE id=$1`, p.ID); err != nil { // p 有进行中的轮 (已停止的会话不会被标为停止中)
		t.Fatal(err)
	}
	if err := e.st.MarkStopping(ctx, []int64{p.ID}, p.ID, session.StopKindStop, "stop", nil); err != nil { // stop 已经处理过 child, 正在收尾 p
		t.Fatal(err)
	}
	res, err := e.st.EnqueueInputActiveWith(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "revive?"}, nil)
	if err != nil || res != store.RefusedStopping {
		t.Fatalf("祖先正在停止, 子会话不接收输入: %v, %v", res, err)
	}
	if cur, _ := e.h.Session(ctx, child.ID); cur.Status != session.Stopped {
		t.Fatalf("子会话不该复活: %+v", cur)
	}
}

// stop 重新扫描子树: 已经停下的子会话如果在两次扫描之间又被唤醒 (这里用被指向的会话的 Stop hook 模拟: 它在子会话停下之后,
// 同一遍扫描里触发), 要再停一次 (不记"处理过的", 否则下一遍扫描跳过它).
func TestStopRescansAndStopsAChildThatCameBackToLife(t *testing.T) {
	db := openDB(t)
	e, _ := newEnvFull(t, db, okModel("x"), Config{}, nil, mkRole("parent", "SessionSpawn(child)"), mkRole("child"))
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent"})
	child := &session.Session{WorkspaceID: 1, ParentSessionID: &p.ID, Depth: 1, Role: "child", Status: session.Stopped}
	if err := e.st.CreateSession(ctx, child); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "work"}); err != nil {
		t.Fatal(err)
	}
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: p.ID, Kind: session.InputUser, Text: "queued"}); err != nil { // p 排队中: 也在这次 stop 里
		t.Fatal(err)
	}
	var revived atomic.Bool
	e.h.seams.beforeStopTx = func(id int64) {
		if id == p.ID && revived.CompareAndSwap(false, true) {
			// child 在这一遍里已经停了; 这条输入在 stop 标记它之前通过了检查, 让它又活了过来.
			_ = e.st.EnqueueInput(ctx, &session.Input{SessionID: child.ID, Kind: session.InputParent, Text: "late"})
		}
	}
	if err := e.h.Stop(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if !revived.Load() {
		t.Fatal("前提: 子会话应被叫醒过")
	}
	if cur, _ := e.h.Session(ctx, child.ID); cur.Status != session.Stopped || cur.Stopping() {
		t.Fatalf("又被唤醒的子会话应被再停一次: %+v", cur)
	}
	if q, _ := e.st.QueuedInputs(ctx, child.ID); len(q) > 0 {
		t.Fatalf("它排队的输入应已作废")
	}
}

// ---- 被停的会话在轮到它之前, 这一轮先自然结束了 ----

// stop 父会话 P: 子树已标为停止中, 还没轮到子会话 C, C 的这一轮自然结束了. C 的这一轮照常按自然结束记录 (事件, 结束原因),
// 父会话在被停的子树里, 什么都不写 (不投成完成通知); C 不因此被激活; 轮到 C 时它没有进行中的轮, 再触发一次 SubagentStop (stop).
func TestAChildThatEndsNaturallyDuringAStopIsRecordedAndNotReactivated(t *testing.T) {
	db := openDB(t)
	gate, cStarted := make(chan struct{}), make(chan struct{})
	var cOnce sync.Once
	m := &roleCtxModel{fn: func(ctx context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		switch {
		case r == "parent" && step == 0:
			return call("a1", "SessionSpawn", `{"description":"d","prompt":"p","role":"slow"}`), nil
		case r == "parent":
			return text("spawned"), nil
		}
		cOnce.Do(func() { close(cStarted) })
		select {
		case <-gate:
			return text("c done"), nil
		case <-ctx.Done():
			return loop.Reply{}, ctx.Err()
		}
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("parent", "SessionSpawn(slow)"), mkRole("slow"))
	defer closeOnce(gate)
	stops := &stopCounter{}
	e.h.RegisterHook(hook.Hook{Name: "count-stop", Event: hook.Stop, Handle: stops.handle})
	e.h.RegisterHook(hook.Hook{Name: "count-substop", Event: hook.SubagentStop, Handle: stops.handle})
	ctx := context.Background()
	p, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "parent", Input: "go"})
	waitCh(t, cStarted)
	e.waitRoundsDone(t, p.ID, 1)
	kids, _ := e.h.Sessions(ctx, store.ListFilter{ParentSessionID: p.ID})
	c := kids[0].ID

	atMark, release := make(chan struct{}), make(chan struct{})
	e.h.seams.afterStopMark = func(id int64) {
		if id == p.ID {
			close(atMark)
			<-release
		}
	}
	defer closeOnce(release)
	stopErr := make(chan error, 1)
	go func() { stopErr <- e.h.Stop(ctx, p.ID) }()
	<-atMark // 子树已标为停止中, 还没轮到 C
	closeOnce(gate)
	waitFor(t, "C 的这一轮按自然结束记录", func() bool { cur, _ := e.h.Session(ctx, c); return roundsDone(cur) == 1 })
	cur := mustSession(t, e, c)
	if cur.EndReason != "natural" || e.reply(cur) != "c done" || !cur.Stopping() || cur.Round != 1 {
		t.Fatalf("C 的这一轮应照常按自然结束记录, 且仍标着停止中: %+v", cur)
	}
	time.Sleep(200 * time.Millisecond)
	if cur := mustSession(t, e, c); cur.Round != 1 || roundsDone(cur) != 1 {
		t.Fatalf("C 不该因此被激活: %+v", cur)
	}
	if n := mustCount(t, db, `SELECT count(*) FROM agent_inputs WHERE session_id=$1 AND from_session_id=$2`, p.ID, c); n != 0 {
		t.Fatalf("父会话在被停的子树里, 不该投成完成通知: %d", n)
	}
	if k := e.eventKinds(t, c); count(k, "SubagentStop:natural") != 1 || count(k, "SubagentStop:stop") != 0 {
		t.Fatalf("此刻 C 只有自然结束的 SubagentStop: %v", k)
	}

	closeOnce(release)
	if err := <-stopErr; err != nil {
		t.Fatal(err)
	}
	if k := e.eventKinds(t, c); count(k, "SubagentStop:natural") != 1 || count(k, "SubagentStop:stop") != 1 {
		t.Fatalf("stop 轮到 C 时再触发一次 SubagentStop (stop), 各恰好一次: %v", k)
	}
	if n := stops.of(c); n != 2 {
		t.Fatalf("C 的 SubagentStop hook 应触发两次 (自然结束, stop): %d", n)
	}
	if k := e.eventKinds(t, p.ID); count(k, "Stop:stop") != 1 {
		t.Fatalf("P 的 Stop (stop) 一次: %v", k)
	}
	for _, id := range []int64{p.ID, c} {
		if cur := mustSession(t, e, id); cur.Status != session.Stopped || cur.Stopping() {
			t.Fatalf("会话 %d 应已停止: %+v", id, cur)
		}
	}
}
