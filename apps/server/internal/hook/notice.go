package hook

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/notification"
)

const (
	noticeTick    = 15 * time.Second
	noticeTimeout = time.Minute
	// workLead 为工作起点的回溯余量：建目标到会话起跑，再到巡检发现，相隔不超过它。
	workLead = 2 * time.Minute
	// workGiveUp 为读不到 Motive 时放弃汇报一段已停止工作的时长。
	workGiveUp = time.Hour
	// goalPage 为单个组织每次读取的最近达成目标数。
	goalPage = "50"
)

// NoticePorts 为 NoticeWatch 所需的入口。
type NoticePorts struct {
	Notifications NoticeNotifications
	Organizations NoticeOrganizations
	// Surveys 与 Probes 提供各组织运行中的测绘与探针作业数。
	Surveys, Probes NoticeJobs
	// Workspaces 提供会话仍在工作的工作空间。
	Workspaces NoticeWorkspaces
	// Plugins 返回插件 HTTP 处理器，经它读取 Motive 的目标与任务。
	Plugins func() http.Handler
	Changes *rt.ChangesHub
}

type NoticeNotifications interface {
	Wanted(ctx context.Context) (map[string]bool, error)
	NotifyGoal(ctx context.Context, orgID int64, organization string, g notification.Goal) error
	ObserveWork(ctx context.Context, working []int64) ([]notification.Work, error)
	CloseWork(ctx context.Context, w notification.Work, organization string, r *notification.Report) error
	ForgetWork(ctx context.Context) error
}

type NoticeOrganizations interface {
	WorkspaceIDs(ctx context.Context) ([]int64, error)
	Names(ctx context.Context, ids []int64) (map[int64]string, error)
}

type NoticeJobs interface {
	RunningByOrganization(ctx context.Context) (map[int64]int64, error)
}

type NoticeWorkspaces interface {
	WorkingWorkspaces(ctx context.Context) ([]int64, error)
}

// NoticeWatch 巡检没有流水的两类事件：Motive 目标达成（按变更流标记改动过的组织）与组织的工作停止。
type NoticeWatch struct {
	p NoticePorts
	// changed 为黑板有改动、待检查目标的组织；all 表示可能有遗漏，须检查全部组织。
	changed map[int64]bool
	all     bool
}

func NewNoticeWatch(p NoticePorts) *NoticeWatch {
	return &NoticeWatch{p: p, changed: map[int64]bool{}, all: true}
}

// Run 巡检直至 ctx 结束。
func (n *NoticeWatch) Run(ctx context.Context) {
	frames, stop := n.p.Changes.Subscribe()
	defer stop()
	tick := time.NewTicker(noticeTick)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case f, ok := <-frames:
			if !ok {
				return // 变更流随停机关闭
			}
			n.all = n.all || f.Reset
			for _, fact := range f.Facts {
				if fact.Plugin == "motive" && fact.Workspace > 0 {
					n.changed[fact.Workspace] = true
				}
			}
		case <-tick.C:
			if err := n.pass(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("watch goals and work for notifications failed", "err", err)
			}
		}
	}
}

func (n *NoticeWatch) pass(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, noticeTimeout)
	defer cancel()
	wanted, err := n.p.Notifications.Wanted(ctx)
	if err != nil {
		return err
	}
	var goalErr error
	if wanted[notification.EventGoalMet] {
		goalErr = n.goals(ctx)
	} else {
		n.changed, n.all = map[int64]bool{}, false
	}
	if !wanted[notification.EventWorkStopped] {
		return errors.Join(goalErr, n.p.Notifications.ForgetWork(ctx))
	}
	return errors.Join(goalErr, n.work(ctx))
}

type motiveGoal struct {
	ID            string    `json:"id"`
	Code          string    `json:"code"`
	Title         string    `json:"title"`
	Status        string    `json:"status"`
	ClosedReason  string    `json:"closed_reason"`
	FinishSummary string    `json:"finish_summary"`
	UpdatedAt     time.Time `json:"updated_at"`
	ClosedAt      time.Time `json:"closed_at"`
}

func (g motiveGoal) notice() notification.Goal {
	out := notification.Goal{ID: g.ID, Code: g.Code, Title: g.Title, Status: g.Status, Conclusion: g.FinishSummary, UpdatedAt: g.UpdatedAt, ClosedAt: g.ClosedAt}
	if out.Conclusion == "" {
		out.Conclusion = g.ClosedReason
	}
	return out
}

type motiveTask struct {
	Code           string    `json:"code"`
	Title          string    `json:"title"`
	Status         string    `json:"status"`
	DispatchStatus string    `json:"dispatch_status"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	StartedAt      time.Time `json:"started_at"`
	EndedAt        time.Time `json:"ended_at"`
}

// notice 的状态同控制台：优先取最近一次派发的状态。
func (t motiveTask) notice() notification.Task {
	out := notification.Task{Code: t.Code, Title: t.Title, Status: t.Status, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt}
	if t.DispatchStatus != "" {
		out.Status = t.DispatchStatus
	}
	for _, at := range []time.Time{t.StartedAt, t.EndedAt} {
		if at.After(out.UpdatedAt) {
			out.UpdatedAt = at
		}
	}
	return out
}

type motiveItems[T any] struct {
	Items []T `json:"items"`
}

func (n *NoticeWatch) motiveGoals(ctx context.Context, org int64, query string) ([]notification.Goal, error) {
	list, err := callMotive[motiveItems[motiveGoal]](ctx, n.p.Plugins, http.MethodGet, org, "goals"+query, nil)
	out := make([]notification.Goal, len(list.Items))
	for i, g := range list.Items {
		out[i] = g.notice()
	}
	return out, err
}

// absent 判断读不到黑板是否因为没有可读的：Motive 未运行，或组织已不存在。
func absent(err error) bool {
	return errors.Is(err, ErrMotiveAbsent) || errors.Is(err, errMotiveNotFound)
}

// goals 检查黑板有改动的组织，通知其中新达成的目标；读取失败的组织留待下次。
func (n *NoticeWatch) goals(ctx context.Context) error {
	if !n.all && len(n.changed) == 0 {
		return nil
	}
	ids := slices.Sorted(maps.Keys(n.changed))
	if n.all {
		all, err := n.p.Organizations.WorkspaceIDs(ctx)
		if err != nil {
			return err
		}
		ids = all
	}
	names, err := n.p.Organizations.Names(ctx, ids)
	if err != nil {
		return err
	}
	n.changed, n.all = map[int64]bool{}, false
	var errs []error
	for _, org := range ids {
		if _, ok := names[org]; !ok {
			continue
		}
		if err := n.goalsOf(ctx, org, names[org]); err != nil {
			n.changed[org] = true
			if !absent(err) {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (n *NoticeWatch) goalsOf(ctx context.Context, org int64, name string) error {
	goals, err := n.motiveGoals(ctx, org, "?status=met&limit="+goalPage)
	if err != nil {
		return err
	}
	for _, g := range goals {
		if err := n.p.Notifications.NotifyGoal(ctx, org, name, g); err != nil {
			return err
		}
	}
	return nil
}

// working 返回仍在工作的组织：会话在工作，或有运行中的测绘与探针作业。
func (n *NoticeWatch) working(ctx context.Context) ([]int64, error) {
	busy := map[int64]bool{}
	workspaces, err := n.p.Workspaces.WorkingWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	for _, id := range workspaces {
		busy[id] = true
	}
	for _, jobs := range []NoticeJobs{n.p.Surveys, n.p.Probes} {
		running, err := jobs.RunningByOrganization(ctx)
		if err != nil {
			return nil, err
		}
		for id := range running {
			busy[id] = true
		}
	}
	// 规则编写工作空间与已删除的组织不计入。
	names, err := n.p.Organizations.Names(ctx, slices.Collect(maps.Keys(busy)))
	if err != nil {
		return nil, err
	}
	return slices.Sorted(maps.Keys(names)), nil
}

// work 推进各组织的工作起止，汇报已停止的工作。
func (n *NoticeWatch) work(ctx context.Context) error {
	working, err := n.working(ctx)
	if err != nil {
		return err
	}
	stopped, err := n.p.Notifications.ObserveWork(ctx, working)
	if err != nil || len(stopped) == 0 {
		return err
	}
	ids := make([]int64, len(stopped))
	for i, w := range stopped {
		ids[i] = w.OrganizationID
	}
	names, err := n.p.Organizations.Names(ctx, ids)
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range stopped {
		report, err := n.report(ctx, w)
		if err != nil && !absent(err) {
			errs = append(errs, err)
			if time.Since(w.IdleAt) < workGiveUp {
				continue
			}
		}
		errs = append(errs, n.p.Notifications.CloseWork(ctx, w, names[w.OrganizationID], report))
	}
	return errors.Join(errs...)
}

// report 读取黑板的全部目标与任务；这段工作没有动过任何目标与任务时返回 nil（如普通对话），不汇报。
func (n *NoticeWatch) report(ctx context.Context, w notification.Work) (*notification.Report, error) {
	goals, err := n.motiveGoals(ctx, w.OrganizationID, "")
	if err != nil {
		return nil, err
	}
	tasks, err := callMotive[motiveItems[motiveTask]](ctx, n.p.Plugins, http.MethodGet, w.OrganizationID, "tasks", nil)
	if err != nil {
		return nil, err
	}
	out := &notification.Report{Goals: goals, Tasks: make([]notification.Task, len(tasks.Items))}
	since := w.StartedAt.Add(-workLead)
	touched := slices.ContainsFunc(goals, func(g notification.Goal) bool { return g.UpdatedAt.After(since) })
	for i, t := range tasks.Items {
		out.Tasks[i] = t.notice()
		touched = touched || out.Tasks[i].UpdatedAt.After(since)
	}
	if !touched {
		return nil, nil
	}
	return out, nil
}
