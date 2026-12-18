package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 控制台只读透视与配置修改接口, 不改变会话运行状态且不触发 hook.

type (
	UsageQuery        = store.UsageQuery
	UsageAggregate    = store.UsageAggregate
	ActivityQuery     = store.ActivityQuery
	Activity          = store.Activity
	WorkspaceActivity = store.WorkspaceActivity
	LiveSession       = store.LiveSession
	FinishedRound     = store.FinishedRound
	LatestSession     = store.LatestSession
	Checkpoint        = store.Checkpoint
	MessageTurn       = store.MessageTurn
)

var ErrNoSuchModel = errors.New("no such model")

var ErrNoModel = errors.New("no model is configured")

var ErrEmptyTitle = errors.New("the title is empty")

// SetModel 设置会话模型 (下轮生效); 空串回退至 Role 声明或全局默认.
func (h *Harness) SetModel(ctx context.Context, id int64, model string) error {
	if h.isClosed() {
		return ErrClosed
	}
	model = strings.TrimSpace(model)
	if model != "" {
		if _, err := h.model.Resolve(ctx, model); err != nil {
			return fmt.Errorf("%w: %q: %v", ErrNoSuchModel, model, err)
		}
	}
	return h.st.SetSessionModel(ctx, id, model)
}

func (h *Harness) CheckModel(ctx context.Context, model string) error {
	if _, err := h.model.Resolve(ctx, strings.TrimSpace(model)); err != nil {
		return fmt.Errorf("%w: %q: %v", ErrNoSuchModel, model, err)
	}
	return nil
}

// SetThinking 设置思考模式 (下轮生效); 空串回退至 Role 声明或全局默认.
func (h *Harness) SetThinking(ctx context.Context, id int64, thinking string) error {
	if h.isClosed() {
		return ErrClosed
	}
	return h.st.SetSessionThinking(ctx, id, strings.TrimSpace(thinking))
}

// SetEffort 设置推理强度 (下轮生效); 空串回退至 Role 声明或全局默认.
func (h *Harness) SetEffort(ctx context.Context, id int64, effort string) error {
	if h.isClosed() {
		return ErrClosed
	}
	return h.st.SetSessionEffort(ctx, id, strings.TrimSpace(effort))
}

// ApplyModel 批量更新全部顶层会话模型 (下轮生效, 不含子会话), model 不能为空.
func (h *Harness) ApplyModel(ctx context.Context, model string) (int, error) {
	if h.isClosed() {
		return 0, ErrClosed
	}
	model = strings.TrimSpace(model)
	if model == "" {
		return 0, fmt.Errorf("%w: a model is required", ErrNoSuchModel)
	}
	if _, err := h.model.Resolve(ctx, model); err != nil {
		return 0, fmt.Errorf("%w: %q: %v", ErrNoSuchModel, model, err)
	}
	return h.st.SetTopLevelModels(ctx, model)
}

// Rename 修改顶层会话标题并标记为手动固定; 子会话返回 ErrNotTopLevel.
func (h *Harness) Rename(ctx context.Context, id int64, title string) error {
	if h.isClosed() {
		return ErrClosed
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return ErrEmptyTitle
	}
	if err := h.requireTopLevel(ctx, id); err != nil {
		return err
	}
	return h.st.SetTitle(ctx, id, title)
}

// SetArchived 切换顶层会话归档标记 (仅影响列表筛选, 不改变运行状态与输入接收); 子会话返回 ErrNotTopLevel.
func (h *Harness) SetArchived(ctx context.Context, id int64, archived bool) error {
	if h.isClosed() {
		return ErrClosed
	}
	if err := h.requireTopLevel(ctx, id); err != nil {
		return err
	}
	return h.st.SetArchived(ctx, id, archived)
}

// SetInternal 设置顶层会话 (连同子会话) 是否为内部会话, 下一轮起生效; 子会话返回 ErrNotTopLevel.
func (h *Harness) SetInternal(ctx context.Context, id int64, internal bool) error {
	if h.isClosed() {
		return ErrClosed
	}
	if err := h.requireTopLevel(ctx, id); err != nil {
		return err
	}
	return h.st.SetInternal(ctx, id, internal)
}

func (h *Harness) requireTopLevel(ctx context.Context, id int64) error {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return err
	}
	if s.ParentSessionID != nil {
		return ErrNotTopLevel
	}
	return nil
}

// HistoryBefore 按 seq 升序返回 seq < before 的最近 limit 条消息 (before < 0 取最新 limit 条).
func (h *Harness) HistoryBefore(ctx context.Context, id int64, before, limit int) ([]session.Message, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.MessagesBefore(ctx, id, before, limit)
}

func (h *Harness) HistoryRounds(ctx context.Context, id int64, before, rounds, bytes int) ([]session.Message, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.MessagesRounds(ctx, id, before, rounds, bytes)
}

func (h *Harness) HistoryRoundsAfter(ctx context.Context, id int64, after, rounds, bytes int) ([]session.Message, error) {
	if _, err := h.st.Session(ctx, id); err != nil {
		return nil, err
	}
	return h.st.MessagesRoundsAfter(ctx, id, after, rounds, bytes)
}

type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Schema      json.RawMessage `json:"schema"`
	ReadOnly    bool            `json:"read_only"`
}

type ToolCalls struct {
	Name string `json:"name"`
	CallStats
}

// SessionUsage 为会话累计 token 用量 (InputTokens 含缓存子项) 与当前上下文读数.
type SessionUsage struct {
	InputTokens              int `json:"input_tokens"`
	CachedInputTokens        int `json:"cached_input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
	OutputTokens             int `json:"output_tokens"`
	ReasoningOutputTokens    int `json:"reasoning_output_tokens"`
	Requests                 int `json:"requests"`
	// ContextTokens 与自动压缩共用 loop.ContextTokens 口径.
	ContextTokens int `json:"context_tokens"`
	// Model 与 ContextWindow 取下轮解析画像, 解析失败均为零值.
	Model         string `json:"model"`
	ContextWindow int    `json:"context_window"`
}

type RuntimeInfo struct {
	Status session.Status `json:"status"`
	// FollowsDefault 为 true 表示会话未覆盖模型, 跟随 Role 声明或全局默认.
	FollowsDefault bool `json:"follows_default"`
	// Workdir 为工作目录路径 (不触发创建).
	Workdir     string `json:"workdir"`
	Environment string `json:"environment"`
}

// SessionMeta 为会话透视视图; SystemPrompt 与 Tools 按当前 Role 实时计算 (Role 缺失时为空).
type SessionMeta struct {
	SessionID    int64        `json:"session_id"`
	Role         string       `json:"role"`
	Title        string       `json:"title"`
	SystemPrompt string       `json:"system_prompt"`
	Tools        []ToolSpec   `json:"tools"`
	ToolCalls    []ToolCalls  `json:"tool_calls"`
	Usage        SessionUsage `json:"usage"`
	Runtime      RuntimeInfo  `json:"runtime"`
}

// effective 解析模型, 思考模式与推理强度: 会话覆盖值优先, 其次 Role 声明, 缺省由全局默认兜底.
func effective(s *session.Session, r *role.Role) (model, thinking, effort string) {
	model, thinking, effort = s.Model, s.Thinking, s.Effort
	if r == nil {
		return
	}
	if model == "" {
		model = r.Model
	}
	if thinking == "" {
		thinking = r.Thinking
	}
	if effort == "" {
		effort = r.Effort
	}
	return
}

func (h *Harness) nextProfile(ctx context.Context, s *session.Session, r *role.Role) loop.Profile {
	model, _, _ := effective(s, r)
	p, err := h.model.Resolve(ctx, model)
	if err != nil {
		return loop.Profile{}
	}
	return p
}

func (h *Harness) SessionUsage(ctx context.Context, id int64) (*SessionUsage, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	r, _ := h.catalog.Role(s.Role)
	return h.sessionUsage(ctx, s, r)
}

func (h *Harness) sessionUsage(ctx context.Context, s *session.Session, r *role.Role) (*SessionUsage, error) {
	u, err := h.st.SessionUsage(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	n, err := h.st.SessionRequests(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	hist, err := h.st.MessagesForRun(ctx, s.ID)
	if err != nil {
		return nil, err
	}
	// 按下轮完整请求规格计算上下文大小; Role 缺失时仅解析模型画像.
	var spec loop.Spec
	if r == nil {
		spec.Profile = h.nextProfile(ctx, s, r)
	} else if rs, err := h.requestSpec(ctx, &sessionEnv{h: h, s: s, r: r}, nil); err == nil {
		spec = rs
	}
	return &SessionUsage{
		InputTokens: u.Input, CachedInputTokens: u.CacheRead, CacheCreationInputTokens: u.CacheWrite, OutputTokens: u.Output,
		ReasoningOutputTokens: u.Reasoning, Requests: n, ContextTokens: loop.ContextTokens(spec, toLoopMessages(h.life.history(s, hist))),
		Model: spec.Profile.Model, ContextWindow: spec.Profile.Window,
	}, nil
}

func (h *Harness) SessionMeta(ctx context.Context, id int64) (*SessionMeta, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	r, ok := h.sessionRole(ctx, s)
	usage, err := h.sessionUsage(ctx, s, r)
	if err != nil {
		return nil, err
	}
	aggs, err := h.st.ToolCallAggregates(ctx, ToolCallQuery{SessionID: id})
	if err != nil {
		return nil, err
	}
	m := &SessionMeta{
		SessionID: s.ID, Role: s.Role, Title: s.Title, Tools: []ToolSpec{}, ToolCalls: []ToolCalls{}, Usage: *usage,
		Runtime: RuntimeInfo{
			Status: s.Status, FollowsDefault: s.Model == "",
			Workdir: h.workspaces.Dir(s.WorkspaceID), Environment: h.workspaces.Environment(s.WorkspaceID),
		},
	}
	for _, a := range aggs {
		m.ToolCalls = append(m.ToolCalls, ToolCalls{Name: a.Name, CallStats: callStats(a, nil)})
	}
	slices.SortFunc(m.ToolCalls, func(a, b ToolCalls) int { return cmp.Or(b.Calls-a.Calls, strings.Compare(a.Name, b.Name)) })
	if !ok {
		return m, nil
	}
	tools, err := h.sessionTools(ctx, s, r)
	if err != nil {
		return nil, err
	}
	m.SystemPrompt = strings.Join(h.systemPrompt(r), "\n\n")
	for _, rt := range tools {
		schema := rt.schema
		if len(schema) == 0 {
			schema = rt.def.Schema
		}
		m.Tools = append(m.Tools, ToolSpec{Name: rt.def.Name, Description: rt.desc, Schema: schema, ReadOnly: rt.def.ReadOnly})
	}
	return m, nil
}

// ContextFragment 为单来源在账本上的一次上下文记录.
type ContextFragment struct {
	Seq int `json:"seq"`
	// Type 为首段类型: text (模型文本), ledger (仅记账) 或 tool_result (附于工具结果).
	Type  string          `json:"type"`
	Op    string          `json:"op,omitempty"`
	State json.RawMessage `json:"state,omitempty"`
	// Texts 为原始文本片段 (保留标签原文).
	Texts []string `json:"texts"`
	// Withheld 为 true 表示因后续撤回或作用域屏蔽已从模型视图剔除 (见 lifecycle.history).
	Withheld  bool      `json:"withheld,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ContextSource 汇总单来源自上次压缩以来的片段及最新账本状态.
type ContextSource struct {
	Source    string            `json:"source"`
	State     json.RawMessage   `json:"state,omitempty"`
	Fragments []ContextFragment `json:"fragments"`
}

// SessionContext 汇总自上次压缩以来各来源上下文与账本, 按登记顺序排列 (未登记历史来源附后).
type SessionContext struct {
	Sources []ContextSource `json:"sources"`
}

func (h *Harness) SessionContext(ctx context.Context, id int64) (*SessionContext, error) {
	s, err := h.st.Session(ctx, id)
	if err != nil {
		return nil, err
	}
	hist, err := h.st.MessagesForRun(ctx, id)
	if err != nil {
		return nil, err
	}
	decoded, held := h.life.withheld(s, hist)
	ledger := ledgerOf(hist)
	by := map[string]*ContextSource{}
	var seen []string
	for i, m := range hist {
		var cur *ContextFragment // 当前消息内连续同来源且无新状态的片段合并为同一条目
		var curSrc string
		for j, p := range decoded[i] {
			if p.Origin == nil {
				cur = nil
				continue
			}
			src := p.Origin.Source
			if cur == nil || src != curSrc || len(p.Origin.State) > 0 {
				curSrc = src
				cs := by[src]
				if cs == nil {
					cs = &ContextSource{Source: src, State: ledger[src], Fragments: []ContextFragment{}}
					by[src] = cs
					seen = append(seen, src)
				}
				cs.Fragments = append(cs.Fragments, ContextFragment{Seq: m.Seq, Type: p.Type, Op: p.Origin.Op, State: p.Origin.State, Texts: []string{}, CreatedAt: m.CreatedAt})
				cur = &cs.Fragments[len(cs.Fragments)-1]
			}
			if p.Type == "text" {
				cur.Texts = append(cur.Texts, p.Text)
			}
			cur.Withheld = cur.Withheld || held[i][j]
		}
	}
	out := &SessionContext{Sources: []ContextSource{}}
	for _, src := range append(h.Sources(), seen...) {
		if cs := by[src]; cs != nil {
			out.Sources = append(out.Sources, *cs)
			delete(by, src)
		}
	}
	return out, nil
}

func (h *Harness) UsageAggregates(ctx context.Context, q UsageQuery) ([]UsageAggregate, error) {
	return h.st.UsageAggregates(ctx, q)
}

func (h *Harness) Activity(ctx context.Context, q ActivityQuery) (*Activity, error) {
	return h.st.Activity(ctx, q)
}
