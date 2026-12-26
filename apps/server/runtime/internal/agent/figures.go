package agent

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/ccobcode/ocellus/runtime/internal/agent/api"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 汇总首页概况数据：工作空间数，运行中工作空间（含 running 或 idle 会话）及失败顶层会话数。

// overviewFigures 读取首页概况；engine 与 harness 在装配完成后注入。
type overviewFigures struct {
	workspaceIDs func(ctx context.Context) ([]int64, error)
	engine       *automator.Engine
	harness      *harness.Harness
	// hidden 返回不计入统计的 Role（非开发者模式下排除表单 Role）。
	hidden func() []string
}

type overviewFacts struct {
	workspaces []int64
	running    map[int64]bool
	failed     map[int64]int
}

// liveSessions 按工作空间统计 running 与 idle 会话数；hidden 为不计入的 Role。
func liveSessions(ctx context.Context, h *harness.Harness, hidden []string) (map[int64]int, error) {
	return h.SessionCounts(ctx, harness.ListFilter{Statuses: []session.Status{session.Running, session.Idle}, ExcludeRoles: hidden})
}

// WorkingWorkspaces 返回仍在工作的工作空间编号（升序）：有 running 或 idle 会话，或有会话在退避上限内等待重试。
func (m *Module) WorkingWorkspaces(ctx context.Context) ([]int64, error) {
	live, err := liveSessions(ctx, m.Harness, contrib.FormRoles(m.catalog.Roles()))
	if err != nil {
		return nil, err
	}
	out, err := m.Engine.RetryingWorkspaces(ctx)
	if err != nil {
		return nil, err
	}
	out = slices.AppendSeq(out, maps.Keys(live))
	slices.Sort(out)
	return slices.Compact(out), nil
}

func (p *overviewFigures) read(ctx context.Context) (*overviewFacts, error) {
	if p.engine == nil || p.harness == nil {
		return nil, errors.New("the overview figures are not ready yet")
	}
	var list []int64
	if p.workspaceIDs != nil {
		var err error
		if list, err = p.workspaceIDs(ctx); err != nil {
			return nil, err
		}
	}
	var hidden []string
	if p.hidden != nil {
		hidden = p.hidden()
	}
	active, err := liveSessions(ctx, p.harness, hidden)
	if err != nil {
		return nil, err
	}
	f := &overviewFacts{workspaces: list, running: map[int64]bool{}}
	for _, id := range list {
		if active[id] > 0 {
			f.running[id] = true
		}
	}
	if f.failed, err = p.harness.SessionCounts(ctx, harness.ListFilter{Failed: true, TopLevel: true, ExcludeRoles: hidden}); err != nil {
		return nil, err
	}
	return f, nil
}

func (p *overviewFigures) overview(ctx context.Context) (*api.OverviewCounts, error) {
	f, err := p.read(ctx)
	if err != nil {
		return nil, err
	}
	c := &api.OverviewCounts{Workspaces: len(f.workspaces), RunningIDs: []int64{}}
	for _, id := range f.workspaces {
		if f.running[id] {
			c.RunningIDs = append(c.RunningIDs, id)
		}
	}
	c.Running = len(c.RunningIDs)
	for _, n := range f.failed {
		c.FailedSessions += n
	}
	return c, nil
}
