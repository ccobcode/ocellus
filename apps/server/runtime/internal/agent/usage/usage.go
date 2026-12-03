// Package usage 汇总模型调用用量报表 (见 @docs/architecture.md), 按时间桶, 模型, 种类, Role, 工作空间与会话分组.
package usage

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type Source interface {
	UsageAggregates(ctx context.Context, q store.UsageQuery) ([]store.UsageAggregate, error)
	SessionsByID(ctx context.Context, ids []int64) (map[int64]*session.Session, error)
}

type Query = store.UsageQuery

// Summary 为 token 用量合计; InputTokens 包含缓存命中与缓存写入子项.
type Summary struct {
	InputTokens              int `json:"input_tokens"`
	CachedInputTokens        int `json:"cached_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	ReasoningOutputTokens    int `json:"reasoning_output_tokens"`
	Requests                 int `json:"requests"`
}

type Bucket struct {
	Bucket string `json:"bucket"`
	Summary
}

type Model struct {
	Model string `json:"model"`
	Summary
}

type Kind struct {
	Kind string `json:"kind"`
	Summary
}

type Role struct {
	Role string `json:"role"`
	Summary
}

type Workspace struct {
	WorkspaceID int64 `json:"workspace_id"`
	Summary
}

type Session struct {
	SessionID   int64  `json:"session_id"`
	WorkspaceID int64  `json:"workspace_id"`
	Title       string `json:"title"`
	Summary
}

// Report 为用量汇总报表; ByBucket 仅含非空时间桶, BySession 仅保留用量最高的 topSessions 个会话.
type Report struct {
	From        *time.Time  `json:"from"`
	To          time.Time   `json:"to"`
	Total       Summary     `json:"total"`
	ByBucket    []Bucket    `json:"by_bucket"`
	ByModel     []Model     `json:"by_model"`
	ByKind      []Kind      `json:"by_kind"`
	ByRole      []Role      `json:"by_role"`
	ByWorkspace []Workspace `json:"by_workspace"`
	BySession   []Session   `json:"by_session"`
}

const topSessions = 20

// Build 查询并汇总用量报表, 同时补全会话标题; From 与 To 由调用方填充.
func Build(ctx context.Context, src Source, q Query) (*Report, error) {
	aggs, err := src.UsageAggregates(ctx, q)
	if err != nil {
		return nil, err
	}
	rep := summarize(aggs)
	ids := make([]int64, len(rep.BySession))
	for i, s := range rep.BySession {
		ids[i] = s.SessionID
	}
	sessions, err := src.SessionsByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range rep.BySession {
		if x := sessions[rep.BySession[i].SessionID]; x != nil {
			rep.BySession[i].Title = x.Title
		}
	}
	return rep, nil
}

func summarize(aggs []store.UsageAggregate) *Report {
	var total Summary
	byBucket, byModel, byKind, byRole := map[string]*Summary{}, map[string]*Summary{}, map[string]*Summary{}, map[string]*Summary{}
	byWorkspace, bySession := map[int64]*Summary{}, map[int64]*Summary{}
	sessionWorkspace := map[int64]int64{}
	for _, a := range aggs {
		total.add(a)
		into(byBucket, a.Bucket).add(a)
		into(byModel, a.Model).add(a)
		into(byKind, a.Kind).add(a)
		into(byRole, a.Role).add(a)
		into(byWorkspace, a.WorkspaceID).add(a)
		if a.SessionID > 0 {
			into(bySession, a.SessionID).add(a)
			sessionWorkspace[a.SessionID] = a.WorkspaceID
		}
	}
	rep := &Report{Total: total, ByBucket: []Bucket{},
		ByModel:     ranked(byModel, func(k string, s Summary) Model { return Model{Model: k, Summary: s} }),
		ByKind:      ranked(byKind, func(k string, s Summary) Kind { return Kind{Kind: k, Summary: s} }),
		ByRole:      ranked(byRole, func(k string, s Summary) Role { return Role{Role: k, Summary: s} }),
		ByWorkspace: ranked(byWorkspace, func(k int64, s Summary) Workspace { return Workspace{WorkspaceID: k, Summary: s} }),
		BySession: ranked(bySession, func(id int64, s Summary) Session {
			return Session{SessionID: id, WorkspaceID: sessionWorkspace[id], Summary: s}
		}),
	}
	for _, k := range slices.Sorted(maps.Keys(byBucket)) {
		rep.ByBucket = append(rep.ByBucket, Bucket{Bucket: k, Summary: *byBucket[k]})
	}
	if len(rep.BySession) > topSessions {
		rep.BySession = rep.BySession[:topSessions]
	}
	return rep
}

// ranked 按总 token 降序, 键升序输出分组明细.
func ranked[K cmp.Ordered, T any](m map[K]*Summary, row func(K, Summary) T) []T {
	keys := slices.SortedFunc(maps.Keys(m), func(a, b K) int {
		return cmp.Or(cmp.Compare(m[b].tokens(), m[a].tokens()), cmp.Compare(a, b))
	})
	out := make([]T, len(keys))
	for i, k := range keys {
		out[i] = row(k, *m[k])
	}
	return out
}

func into[K comparable](m map[K]*Summary, key K) *Summary {
	if v, ok := m[key]; ok {
		return v
	}
	v := &Summary{}
	m[key] = v
	return v
}

func (u *Summary) add(a store.UsageAggregate) {
	u.InputTokens += a.Input
	u.CachedInputTokens += a.Cached
	u.CacheCreationInputTokens += a.CacheWrite
	u.OutputTokens += a.Output
	u.ReasoningOutputTokens += a.Reasoning
	u.Requests += a.Requests
}

func (u Summary) tokens() int { return u.InputTokens + u.OutputTokens }
