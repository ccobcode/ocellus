package agent

import (
	"context"
	"errors"

	"github.com/ccobcode/ocellus/runtime/internal/agent/api"
	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 汇总首页概况数据: 工作空间数, 运行中工作空间 (含 running 或 idle 会话) 及失败顶层会话数.

// overviewFigures 读取首页概况; engine 与 harness 在装配完成后注入.
type overviewFigures struct {
	workspaceIDs func(ctx context.Context) ([]int64, error)
	engine       *automator.Engine
	harness      *harness.Harness
	// hidden 返回不计入统计的 Role (非开发者模式下排除表单 Role).
	hidden func() []string
}

type overviewFacts struct {
	workspaces []int64
	running    map[int64]bool
	failed     map[int64]int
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
	active, err := p.harness.SessionCounts(ctx, harness.ListFilter{Statuses: []session.Status{session.Running, session.Idle}, ExcludeRoles: hidden})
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
