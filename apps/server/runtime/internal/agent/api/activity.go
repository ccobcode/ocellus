package api

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
)

// 工作空间动态查询与进程内短时缓存.

const (
	activityDays        = 14
	activityMaxDays     = 90
	activityLimit       = 40
	activityMaxLimit    = 200
	activityTTL         = 3 * time.Second // 同参数动态查询缓存有效期
	activityLoadTimeout = time.Minute     // 脱离单次请求取消的共享查询超时
)

// activity 处理 GET /activity?days=&tz=&limit= (经 activityCache 缓存与并发合批).
func (h *Handler) activity(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	days := q.Int("days", 0)
	limit, _ := q.Page(activityLimit, activityMaxLimit)
	tz := timeZone(q)
	if q.Fail(w) {
		return
	}
	if days == 0 {
		days = activityDays
	}
	aq := harness.ActivityQuery{Days: min(days, activityMaxDays), TimeZone: tz, Limit: limit, ExcludeRoles: h.hiddenRoles()}
	key := fmt.Sprintf("%d|%s|%d|%s", aq.Days, aq.TimeZone, aq.Limit, strings.Join(aq.ExcludeRoles, ","))
	a, err := h.activityCache.get(r.Context(), key, activityTTL,
		func(ctx context.Context) (*harness.Activity, error) { return h.Harness.Activity(ctx, aq) })
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	view, err := h.activityView(r.Context(), a)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, view)
}

type liveSessionView struct {
	harness.LiveSession
	TeamID           *int64  `json:"team_id,omitempty"`
	TeamName         *string `json:"team_name,omitempty"`
	Label            *string `json:"label,omitempty"`
	Pinned           *bool   `json:"pinned,omitempty"`
	PlannerSessionID *int64  `json:"planner_session_id,omitempty"`
	PlannerTitle     *string `json:"planner_title,omitempty"`
	PlannerRole      *string `json:"planner_role,omitempty"`
}

type activityView struct {
	ByWorkspace []harness.WorkspaceActivity `json:"by_workspace"`
	Live        []liveSessionView           `json:"live"`
	Rounds      []harness.FinishedRound     `json:"rounds"`
	Latest      []harness.LatestSession     `json:"latest"`
}

// activityView 为运行中会话补充所属团队及对应团队置顶 planner 会话信息.
func (h *Handler) activityView(ctx context.Context, a *harness.Activity) (*activityView, error) {
	live := make([]liveSessionView, len(a.Live))
	ids := make([]int64, len(a.Live))
	for i, l := range a.Live {
		live[i] = liveSessionView{LiveSession: l}
		ids[i] = l.SessionID
	}
	if len(ids) > 0 {
		slices.Sort(ids)
		owners, err := h.Engine.Owners(ctx, slices.Compact(ids))
		if err != nil {
			return nil, err
		}
		if len(owners) > 0 {
			type plannerRef struct {
				id    int64
				title string
				role  string
			}
			planners := map[int64]plannerRef{}
			if pinnedIDs, err := h.Engine.PinnedSessions(ctx, 0); err == nil && len(pinnedIDs) > 0 {
				pinnedOwners, oerr := h.Engine.Owners(ctx, pinnedIDs)
				pinnedSessions, serr := h.Harness.SessionsByID(ctx, pinnedIDs)
				if oerr == nil && serr == nil {
					for _, pid := range pinnedIDs {
						po, hasOwner := pinnedOwners[pid]
						ps := pinnedSessions[pid]
						if !hasOwner || ps == nil || ps.DeletedAt != nil {
							continue
						}
						if cur, exists := planners[po.TeamID]; !exists || pid > cur.id {
							planners[po.TeamID] = plannerRef{id: pid, title: ps.Title, role: ps.Role}
						}
					}
				}
			}
			for i := range live {
				o, found := owners[live[i].SessionID]
				if !found {
					continue
				}
				tid, tname, label, pinned := o.TeamID, o.TeamName, o.Label, o.Pinned
				live[i].TeamID, live[i].TeamName, live[i].Label, live[i].Pinned = &tid, &tname, &label, &pinned
				if pl, ok := planners[tid]; ok {
					pid, ptitle, prole := pl.id, pl.title, pl.role
					live[i].PlannerSessionID, live[i].PlannerTitle, live[i].PlannerRole = &pid, &ptitle, &prole
				}
			}
		}
	}
	return &activityView{
		ByWorkspace: a.ByWorkspace,
		Live:        live,
		Rounds:      a.Rounds,
		Latest:      a.Latest,
	}, nil
}

// activityCache 按查询键提供 TTL 缓存与 singleflight 并发合批 (零值可用).
type activityCache struct {
	mu    sync.Mutex
	items map[string]activityEntry
	group singleflight.Group
}

type activityEntry struct {
	at time.Time
	a  *harness.Activity
}

// get 返回 ttl 内缓存或经 singleflight 加载一次; 返回对象在请求间共享, 不可修改.
func (c *activityCache) get(ctx context.Context, key string, ttl time.Duration,
	load func(context.Context) (*harness.Activity, error)) (*harness.Activity, error) {
	c.mu.Lock()
	if e, ok := c.items[key]; ok && time.Since(e.at) < ttl {
		c.mu.Unlock()
		return e.a, nil
	}
	c.mu.Unlock()
	ch := c.group.DoChan(key, func() (any, error) {
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), activityLoadTimeout)
		defer cancel()
		a, err := load(lctx)
		if err != nil {
			return nil, err
		}
		now := time.Now()
		c.mu.Lock()
		if c.items == nil {
			c.items = map[string]activityEntry{}
		}
		for k, e := range c.items {
			if now.Sub(e.at) >= ttl {
				delete(c.items, k)
			}
		}
		c.items[key] = activityEntry{at: now, a: a}
		c.mu.Unlock()
		return a, nil
	})
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return nil, res.Err
		}
		return res.Val.(*harness.Activity), nil
	}
}

// timeZone 解析 IANA 时区参数 tz (缺省 UTC).
func timeZone(q *httpx.Params) string {
	tz := q.Get("tz")
	if tz == "" {
		return "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		q.Invalid("tz")
	}
	return tz
}
