package harness

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// /loop 的间隔换成 cron: 秒向上取整到分钟, 除不尽的取最近的一档.
func TestLoopInterval(t *testing.T) {
	for _, c := range []struct {
		n          int
		unit, cron string
	}{{30, "s", "*/1 * * * *"}, {5, "m", "*/5 * * * *"}, {7, "m", "*/6 * * * *"}, {90, "m", "0 */2 * * *"}, {2, "h", "0 */2 * * *"}, {1, "d", "0 0 */1 * *"}} {
		if got, _ := loopInterval(c.n, c.unit); got != c.cron {
			t.Errorf("%d%s → %s, 应为 %s", c.n, c.unit, got, c.cron)
		}
	}
	if p, ok := loopCommand("/loop 5m 看看构建结果"); !ok || !strings.Contains(p.Text, "CronCreate") || !strings.Contains(p.Text, "<ocellus-loop-prompt><![CDATA[看看构建结果]]></ocellus-loop-prompt>") {
		t.Fatalf("写了间隔: %+v", p)
	}
	if p, ok := loopCommand("/loop 看看构建结果"); !ok || !strings.Contains(p.Text, "ScheduleWakeup") {
		t.Fatalf("没写间隔: %+v", p)
	}
	if _, ok := loopCommand("看看 /loop"); ok {
		t.Fatal("不是 /loop 开头的不处理")
	}
}

// ScheduleWakeup 建一次性的定时, CronCreate 建循环的; 到点把 prompt 作为一条输入发回会话 (带说明), 一次性的触发后删掉, 循环的算下一次;
// 会话正在跑时留到下一次; 子会话不能建.
func TestSchedulesFireIntoTheSession(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var reqs []loop.Request
	var calls int
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		defer mu.Unlock()
		reqs = append(reqs, req)
		calls++
		if calls == 1 {
			return call("c1", "ScheduleWakeup", `{"delaySeconds":120,"prompt":"再看一眼构建","reason":"等构建"}`), nil
		}
		if calls == 2 {
			return call("c2", "CronCreate", `{"cron":"*/5 * * * *","prompt":"巡检一次"}`), nil
		}
		return text("ok"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat", "ScheduleWakeup", "CronCreate", "CronList", "CronDelete"))
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	e.waitState(t, s.ID, session.Stopped)
	list, err := e.st.Schedules(ctx, s.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("两个定时: %+v %v", list, err)
	}
	// 列表按到点时间排; 一次性的与循环的谁先到点取决于现在离下一个整 5 分钟有多远, 所以按种类取.
	if list[1].NextAt.Before(list[0].NextAt) {
		t.Fatalf("先到点的在前: %+v", list)
	}
	wake, cron := list[0], list[1]
	if wake.Recurring {
		wake, cron = cron, wake
	}
	if wake.Cron != "" || wake.Recurring || !cron.Recurring || cron.Cron != "*/5 * * * *" {
		t.Fatalf("一个一次性的, 一个循环的: %+v", list)
	}
	// 还没到点: 不触发.
	e.h.fireDueSchedules(time.Now())
	if got := mustSession(t, e, s.ID); got.Status != session.Stopped {
		t.Fatalf("没到点不触发: %+v", got)
	}
	// 都到点了: 两个都发回, 一起开一轮.
	later := wake.NextAt
	if cron.NextAt.After(later) {
		later = cron.NextAt
	}
	later = later.Add(time.Minute)
	e.h.fireDueSchedules(later)
	e.waitRoundsDone(t, s.ID, 2)
	mu.Lock()
	texts := userTexts(reqs[len(reqs)-1])
	mu.Unlock()
	joined := strings.Join(texts, "|")
	if !strings.Contains(joined, "再看一眼构建") || !strings.Contains(joined, "巡检一次") || !strings.Contains(joined, "not just now by the user") {
		t.Fatalf("prompt 作为输入发回, 带说明: %q", texts)
	}
	list, _ = e.st.Schedules(ctx, s.ID)
	if len(list) != 1 || list[0].ID != cron.ID || !list[0].NextAt.After(later) || list[0].Fired != 1 {
		t.Fatalf("一次性的删掉, 循环的算下一次: %+v", list)
	}
	// 会话正在跑时不发, 留到下一次.
	e.waitState(t, s.ID, session.Stopped)
	if err := e.st.EnqueueInput(ctx, &session.Input{SessionID: s.ID, Kind: session.InputUser, Text: "busy"}); err != nil {
		t.Fatal(err)
	}
	before := list[0].NextAt
	// 让会话保持运行中再检查 (排着的输入使它是运行中).
	if got := mustSession(t, e, s.ID); got.Status == session.Running {
		e.h.fireDueSchedules(before.Add(time.Minute))
		if l, _ := e.st.Schedules(ctx, s.ID); l[0].NextAt != before {
			t.Fatalf("会话在跑时不触发: %+v", l)
		}
	}
	if err := e.h.DeleteSchedule(ctx, list[0].ID); err != nil {
		t.Fatal(err)
	}
}

// 一次性的定时到点时会话正在停止: 投递被拒, 定时原样留着 (记下触发与投递在同一个事务里); 停完之后照常发回, 发过才删掉.
func TestADueWakeupSurvivesARefusedDelivery(t *testing.T) {
	db := openDB(t)
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) { return text("ok"), nil }}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat"))
	ctx := context.Background()
	s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitState(t, s.ID, session.Stopped)
	sc := &store.Schedule{SessionID: s.ID, WorkspaceID: 1, Prompt: "wake up", NextAt: time.Now().Add(-time.Minute)}
	if err := e.st.CreateSchedule(ctx, sc, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET stop_kind='stop' WHERE id=$1`, s.ID); err != nil {
		t.Fatal(err)
	}
	e.h.fireDueSchedules(time.Now())
	if list, err := e.st.Schedules(ctx, s.ID); err != nil || len(list) != 1 || list[0].Fired != 0 {
		t.Fatalf("a refused delivery keeps the wakeup: %+v %v", list, err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE agent_sessions SET stop_kind='' WHERE id=$1`, s.ID); err != nil {
		t.Fatal(err)
	}
	e.h.fireDueSchedules(time.Now())
	e.waitRoundsDone(t, s.ID, 2)
	if list, err := e.st.Schedules(ctx, s.ID); err != nil || len(list) != 0 {
		t.Fatalf("a delivered wakeup is removed: %+v %v", list, err)
	}
}

// Monitor: 命令输出的新行作为事件送给会话 (闲着时开新的一轮), 最后的事件排在完成通知之前.
func TestMonitorDeliversOutputLinesAsEvents(t *testing.T) {
	cmd := `for i in 1 2 3; do echo "line-$i"; sleep 0.5; done`
	in, _ := json.Marshal(map[string]any{"command": cmd, "description": "盯着行"})
	e, _ := shellEnv(t, &scriptModel{handler: func(_ string, _ loop.Request, step int) (loop.Reply, error) {
		if step == 0 {
			return call("c1", "Monitor", string(in)), nil
		}
		return text("ok"), nil
	}}, Config{})
	s := startWorker(t, e)
	waitShell(t, e, s.ID, ended)
	waitFor(t, "完成通知进了历史", func() bool { return strings.Contains(e.historyText(t, s.ID), "stream ended") })
	e.waitState(t, s.ID, session.Stopped)
	h := e.historyText(t, s.ID)
	first, done := strings.Index(h, "Monitor event:"), strings.Index(h, `Monitor "盯着行" stream ended`)
	if first < 0 || first > done {
		t.Fatalf("事件在完成通知之前:\n%s", h)
	}
	events := h[first:done]
	for _, want := range []string{"line-1", "line-2", "line-3", "盯着行"} {
		if !strings.Contains(events, want) {
			t.Fatalf("事件里有 %s:\n%s", want, events)
		}
	}
}

// ScheduleWakeup 的 delaySeconds 钳到 [60, 3600] (同 Claude Code), 不报错.
func TestScheduleWakeupClampsTheDelay(t *testing.T) {
	db := openDB(t)
	var n atomic.Int32
	m := &scriptModel{handler: func(_ string, _ loop.Request, _ int) (loop.Reply, error) {
		switch n.Add(1) {
		case 1:
			return call("c1", "ScheduleWakeup", `{"delaySeconds":5,"prompt":"soon","reason":"r"}`), nil
		case 2:
			return call("c2", "ScheduleWakeup", `{"delaySeconds":99999,"prompt":"late","reason":"r"}`), nil
		}
		return text("ok"), nil
	}}
	e, _ := newEnvFull(t, db, m, Config{}, nil, mkRole("chat", "ScheduleWakeup"))
	ctx := context.Background()
	before := time.Now()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "go"})
	e.waitRoundsDone(t, s.ID, 1)
	list, err := e.st.Schedules(ctx, s.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("two schedules: %+v %v", list, err)
	}
	for _, sc := range list {
		want := time.Minute
		if sc.Prompt == "late" {
			want = time.Hour
		}
		if d := sc.NextAt.Sub(before); d < want || d > want+time.Minute {
			t.Errorf("%s: due in %s, want about %s", sc.Prompt, d, want)
		}
	}
}
