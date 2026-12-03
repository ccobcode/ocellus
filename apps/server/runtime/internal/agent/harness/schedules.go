package harness

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/clip"
)

// 定时任务 (CronCreate / CronList / CronDelete / ScheduleWakeup, 沿用 Claude Code 语义): 到点以 InputSchedule 投递至所属顶层会话.

const (
	maxSchedules = 20
	scheduleTick = 30 * time.Second
	minWakeup    = 60
	maxWakeup    = 3600
)

// ErrTooManySchedules 表示工作空间定时数量达到上限.
var ErrTooManySchedules = store.ErrTooManySchedules

var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// scheduleEnv 校验定时工具仅限顶层会话调用.
func scheduleEnv(env tool.Env) (*sessionEnv, error) {
	e := env.(*sessionEnv)
	if e.s.ParentSessionID != nil {
		return nil, errors.New("a child session cannot create schedules: schedules belong to top-level sessions; hand scheduling back to the parent")
	}
	return e, nil
}

type wakeupInput struct {
	DelaySeconds int    `json:"delaySeconds" jsonschema:"Seconds from now to wake up. Clamped to [60, 3600] by the runtime."`
	Reason       string `json:"reason" jsonschema:"One short sentence explaining the chosen delay. Shown to the user. Be specific."`
	Prompt       string `json:"prompt" jsonschema:"The message sent back to you on wake-up (say clearly what to do then)"`
}

func scheduleWakeupDef() tool.Def {
	return tool.Typed(tool.Def{
		Name: "ScheduleWakeup",
		Description: "Schedule when to resume work: after delaySeconds (clamped to [60, 3600]) the prompt is sent back to this session as a new message, once. " +
			"Use a short delay when what you wait for changes quickly (a task is running, a reply is expected) and a long one when nothing is moving. " +
			"Stop calling it when there is nothing left to check. If the session is busy when the time comes, the message waits until it is idle.",
	}, func(ctx context.Context, env tool.Env, a wakeupInput) tool.Result {
		e, err := scheduleEnv(env)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		if strings.TrimSpace(a.Prompt) == "" {
			return tool.Errorf("prompt must not be empty")
		}
		delay := time.Duration(min(max(a.DelaySeconds, minWakeup), maxWakeup)) * time.Second
		at := time.Now().Add(delay)
		sc := &store.Schedule{SessionID: e.s.ID, WorkspaceID: e.s.WorkspaceID, Prompt: a.Prompt, Reason: strings.TrimSpace(a.Reason), NextAt: at}
		if err := e.h.st.CreateSchedule(ctx, sc, maxSchedules); err != nil {
			return tool.Errorf("%v", err)
		}
		return tool.Text(fmt.Sprintf("Scheduled wake-up %d at %s (in %s); the prompt will be sent back to you then. Cancel it with CronDelete(id=%d).",
			sc.ID, at.Format("15:04:05"), delay, sc.ID))
	})
}

func cronCreateDef() tool.Def {
	type input struct {
		Cron      string `json:"cron" jsonschema:"A 5-field cron expression (minute hour day month weekday) in the server time zone, such as */5 * * * * for every 5 minutes"`
		Prompt    string `json:"prompt" jsonschema:"The message sent back to you each time (say clearly what to do)"`
		Recurring *bool  `json:"recurring,omitempty" jsonschema:"Default true: fires repeatedly; false fires only once, at the next time"`
	}
	return tool.Typed(tool.Def{
		Name: "CronCreate",
		Description: "Create a schedule (like Claude Code's CronCreate): at each cron time the prompt is sent back to this session as a new message. Use it when the user asks you to do something regularly or at a given time. " +
			"If the session is busy when the time comes, the message waits until it is idle; times missed while the server was down are made up once. At most 20 per workspace; list them with CronList and delete with CronDelete.",
	}, func(ctx context.Context, env tool.Env, a input) tool.Result {
		e, err := scheduleEnv(env)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		spec, err := cronParser.Parse(strings.TrimSpace(a.Cron))
		if err != nil {
			return tool.Errorf("Invalid cron expression (5 fields: minute hour day month weekday): %v", err)
		}
		if strings.TrimSpace(a.Prompt) == "" {
			return tool.Errorf("prompt must not be empty")
		}
		recurring := a.Recurring == nil || *a.Recurring
		next := spec.Next(time.Now())
		sc := &store.Schedule{SessionID: e.s.ID, WorkspaceID: e.s.WorkspaceID, Cron: strings.TrimSpace(a.Cron), Prompt: a.Prompt, Recurring: recurring, NextAt: next}
		if err := e.h.st.CreateSchedule(ctx, sc, maxSchedules); err != nil {
			return tool.Errorf("%v", err)
		}
		kind := "recurring"
		if !recurring {
			kind = "one-shot"
		}
		return tool.Text(fmt.Sprintf("Scheduled %d (%s, %s); next run %s. Delete it with CronDelete(id=%d).", sc.ID, sc.Cron, kind, next.Format("2006-01-02 15:04"), sc.ID))
	})
}

func cronListDef() tool.Def {
	type input struct{}
	return tool.Typed(tool.Def{
		Name:        "CronList",
		Description: "List this session's schedules (made by CronCreate and ScheduleWakeup): id, time, next run, content.",
		ReadOnly:    true,
	}, func(ctx context.Context, env tool.Env, _ input) tool.Result {
		e := env.(*sessionEnv)
		list, err := e.h.st.Schedules(ctx, e.s.ID)
		if err != nil {
			return tool.Errorf("%v", err)
		}
		if len(list) == 0 {
			return tool.Text("This session has no schedules.")
		}
		var b strings.Builder
		for _, sc := range list {
			when := "once"
			if sc.Cron != "" {
				when = sc.Cron
				if !sc.Recurring {
					when += " (once)"
				}
			}
			fmt.Fprintf(&b, "%d [%s] next %s: %s\n", sc.ID, when, sc.NextAt.Format("2006-01-02 15:04"), clip.Runes(oneLine(sc.Prompt), 200))
		}
		return tool.Text(b.String())
	})
}

func cronDeleteDef() tool.Def {
	type input struct {
		ID tool.ID `json:"id" jsonschema:"The schedule's id"`
	}
	return tool.Typed(tool.Def{
		Name:        "CronDelete",
		Description: "Delete one of this session's schedules (made by CronCreate and ScheduleWakeup).",
	}, func(ctx context.Context, env tool.Env, a input) tool.Result {
		e := env.(*sessionEnv)
		sc, err := e.h.st.Schedule(ctx, int64(a.ID))
		if err != nil || sc.SessionID != e.s.ID {
			return tool.Errorf("This session has no schedule %d", a.ID)
		}
		if err := e.h.st.DeleteSchedule(ctx, int64(a.ID)); err != nil {
			return tool.Errorf("%v", err)
		}
		return tool.Text(fmt.Sprintf("Deleted schedule %d.", a.ID))
	})
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// DeleteSchedule 删除一条定时任务.
func (h *Harness) DeleteSchedule(ctx context.Context, id int64) error {
	return h.st.DeleteSchedule(ctx, id)
}

// startScheduler 启动定时巡检与孤儿会话兜底唤醒 (reviveOrphans), 进程内仅启动一次, 随关闭退出.
func (h *Harness) startScheduler() {
	h.schedOnce.Do(func() {
		h.wg.Go(func() {
			defer Guard("scheduler")
			t := time.NewTicker(scheduleTick)
			defer t.Stop()
			for {
				h.fireDueSchedules(time.Now())
				h.reviveOrphans()
				select {
				case <-h.shutdown.Done():
					return
				case <-t.C:
				}
			}
		})
	})
}

// errNotFired 表示本次巡检跳过触发, 留待下次巡检.
var errNotFired = errors.New("schedule not fired")

// fireDueSchedules 投递到期定时: 清理子会话与只读会话的定时, 运行中会话顺延;
// 循环定时按当前时间推进下一次触发 (错过仅补一次), 一次性定时与投递在同事务内删除.
func (h *Harness) fireDueSchedules(now time.Time) {
	if h.isClosed() {
		return
	}
	due, err := h.st.DueSchedules(background(), now)
	if err != nil {
		slog.Warn("read due schedules", "err", err)
		return
	}
	sent := map[int64]bool{} // 同一轮巡检内已投递的会话允许继续并入同批到期定时
	for _, sc := range due {
		s, err := h.st.Session(background(), sc.SessionID)
		if errors.Is(err, store.ErrNotFound) {
			continue // 随会话级联删除
		}
		if err != nil {
			continue
		}
		if s.ParentSessionID != nil || s.ReadOnlyReason != "" {
			_ = h.st.DeleteSchedule(background(), sc.ID)
			continue
		}
		var next *time.Time
		if sc.Cron != "" && sc.Recurring {
			if spec, err := cronParser.Parse(sc.Cron); err == nil {
				n := spec.Next(now)
				next = &n
			}
		}
		res, err := h.st.EnqueueInputActiveWith(background(), &session.Input{
			SessionID: s.ID, Kind: session.InputSchedule, Text: sc.Prompt, Sender: fmt.Sprintf("schedule:%d", sc.ID),
		}, func(ctx context.Context, tx *store.Store) error {
			// 已持会话行锁, 状态至提交期间不变.
			cur, err := tx.Session(ctx, s.ID)
			if err != nil {
				return err
			}
			if cur.Status == session.Running && !sent[s.ID] {
				return errNotFired
			}
			if ok, err := tx.FireSchedule(ctx, sc, next); err != nil || !ok {
				return cmp.Or(err, errNotFired)
			}
			return nil
		})
		if errors.Is(err, errNotFired) || (err == nil && res != store.Enqueued) {
			continue
		}
		if err != nil {
			slog.Warn("schedule not delivered", "schedule", sc.ID, "session", s.ID, "err", err)
			continue
		}
		sent[s.ID] = true
		h.wake(s.ID)
	}
}

// scheduleContext 为定时触发的输入附加 <ocellus-scheduled-task> 来源说明.
type scheduleContext struct{}

func (c scheduleContext) register(l *lifecycle) { l.on(RoundInput, "schedules", c.note) }

// scheduleState 记录触发本次输入的定时 ID, 供控制台标注.
type scheduleState struct {
	Schedule string `json:"schedule"`
}

func (scheduleContext) note(_ context.Context, o *Occasion) Contribution {
	id, ok := strings.CutPrefix(o.Input.Sender, "schedule:")
	if o.Input.Kind != session.InputSchedule || !ok {
		return Contribution{}
	}
	text := fmt.Sprintf("This message was sent back by schedule #%s when it came due (arranged earlier), not just now by the user. Do what it says.", id)
	return Contribution{Parts: []loop.Part{textPart(ocellusScheduledTask{ID: id, Text: text})}, State: scheduleState{Schedule: id}}
}
