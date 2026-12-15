package automator

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/deadline"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/runstore"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/backoff"
	"github.com/ccobcode/ocellus/runtime/internal/event"
)

const (
	eventBatch  = 100
	heldRecheck = time.Minute
	timerRetry  = time.Second
	timerIdle   = time.Hour
)

var ruleTimeout = time.Minute
var deliverRetry = backoff.Policy{Initial: 200 * time.Millisecond, Max: 2 * time.Second, Attempts: 3}
var persistRetry = backoff.Policy{Initial: 200 * time.Millisecond, Max: 5 * time.Second}
var stuckGrace = 10 * time.Second
var holdBackoff = backoff.Policy{Initial: 30 * time.Second, Max: 5 * time.Minute}

type boundRule struct {
	automatorID string
	Rule
	key string // <automator id>/<rule>
}

type boundHook struct {
	automatorID string
	hook.Hook
}

// harnessAPI 约束引擎与 Scope 依赖的 Harness 能力.
type harnessAPI interface {
	CreateSession(ctx context.Context, p harness.CreateParams) (*session.Session, error)
	Send(ctx context.Context, id int64, p harness.SendParams) error
	Stop(ctx context.Context, id int64) error
	Session(ctx context.Context, id int64) (*session.Session, error)
	SessionsByID(ctx context.Context, ids []int64) (map[int64]*session.Session, error)
	History(ctx context.Context, id int64, after, limit int) ([]session.Message, error)
	ToolCallRecords(ctx context.Context, q harness.ToolCallRecordQuery) ([]harness.ToolCallRecord, error)
	ToolCallRecord(ctx context.Context, sessionID int64, toolUseID string) (*harness.ToolCallRecord, error)
	SubscribeLifecycle(subs []harness.Subscription) error
	RegisterHook(h hook.Hook) error
	PrepareHooks(hooks []hook.Hook) (func(), error)
}

// Engine 解释执行 Automator 声明并按团队 (agent_teams) 路由事件.
type Engine struct {
	st  *store.Store
	rs  *runstore.Store
	api harnessAPI

	config atomic.Pointer[engineConfig]

	// LookupWorkspace 校验工作空间存在性 (可选).
	LookupWorkspace func(ctx context.Context, workspaceID int64) (WorkspaceInfo, error)
	// OnSessionChanged 在团队会话展示元数据 (pinned, attention, retry_plan) 变更时通知变更流 (可选).
	OnSessionChanged func(workspaceID int64)
	// OnTeamActive 在带模板团队首次于工作空间活跃时补种模板 Skill (可选).
	OnTeamActive func(ctx context.Context, workspaceID int64, automatorID, template string)
	// LocaleOf 读取请求语言用于按语言缓存团队模板目录 (可选).
	LocaleOf func(context.Context) string

	mu     sync.Mutex
	cancel context.CancelFunc
	closed bool
	wg     sync.WaitGroup

	tplMu    sync.RWMutex
	tplCache map[string]*TeamTemplates

	written      chan struct{}
	reconfigured chan struct{}

	held  map[int64]*heldEvent
	stale bool
}

type heldEvent struct {
	notBefore time.Time
	timeouts  int
	done      map[string]bool
	teams     map[int64]bool
	stuck     map[string]<-chan struct{}
}

// WorkspaceInfo 描述工作空间基础信息.
type WorkspaceInfo struct {
	Exists      bool
	Foreign     bool
	Name        string
	Description string
}

type engineConfig struct {
	rules       []*boundRule
	hooks       []boundHook
	domainKinds map[string]bool
	lifecycle   []harness.Subscription
	declared    []string
	infos       map[string]AutomatorInfo
	teams       map[string]*TeamPort
}

func (e *Engine) cfg() *engineConfig { return e.config.Load() }

// NewEngine 校验并装配 Automator 声明.
func NewEngine(st *store.Store, api harnessAPI, automators ...Automator) (*Engine, error) {
	e := &Engine{st: st, rs: runstore.New(st), api: api, written: make(chan struct{}, 1), reconfigured: make(chan struct{}, 1)}
	cfg, err := e.buildConfig(automators)
	if err != nil {
		return nil, err
	}
	e.config.Store(cfg)
	return e, nil
}

func (e *Engine) buildConfig(automators []Automator) (*engineConfig, error) {
	cfg := &engineConfig{domainKinds: map[string]bool{}, infos: map[string]AutomatorInfo{}, teams: map[string]*TeamPort{}}
	for _, a := range automators {
		if a.ID == "" {
			return nil, fmt.Errorf("Automator %q has no id", a.Name)
		}
		if err := ValidateID(a.ID); err != nil {
			return nil, err
		}
		if _, dup := cfg.infos[a.ID]; dup {
			return nil, fmt.Errorf("duplicate Automator id %q", a.ID)
		}
		plugin := PluginOf(a.ID)
		roles := []string{}
		for _, r := range a.Roles {
			if r != role.BaseName {
				if err := ValidateID(r); err != nil {
					return nil, fmt.Errorf("Automator %s: invalid role %q in roles", a.ID, r)
				}
			}
			roles = append(roles, r)
		}
		name := a.Name
		if name == "" {
			name = a.ID
		}
		cfg.declared = append(cfg.declared, a.ID)
		cfg.infos[a.ID] = AutomatorInfo{ID: a.ID, Name: name, Description: a.Description, Plugin: plugin, Roles: roles, Team: a.Team != nil}
		if a.Team != nil {
			cfg.teams[a.ID] = a.Team
		}
		rules := map[string]bool{}
		for _, r := range a.Rules {
			if r.Name == "" || rules[r.Name] {
				return nil, fmt.Errorf("Automator %s: rule name %q is empty or duplicate", a.ID, r.Name)
			}
			if err := ValidateRuleName(r.Name); err != nil {
				return nil, fmt.Errorf("Automator %s: %w", a.ID, err)
			}
			rules[r.Name] = true
			if r.Do == nil {
				return nil, fmt.Errorf("rule %s/%s has no action", a.ID, r.Name)
			}
			if err := r.On.Validate(); err != nil {
				return nil, fmt.Errorf("rule %s/%s: %w", a.ID, r.Name, err)
			}
			if r.On.kind == triggerDomain {
				cfg.domainKinds[r.On.domain] = true
			}
			if r.On.kind == triggerHook {
				cfg.lifecycle = append(cfg.lifecycle, harness.Subscription{Kind: r.On.hook, Tools: r.On.tools})
			}
			cfg.rules = append(cfg.rules, &boundRule{automatorID: a.ID, Rule: r, key: a.ID + "/" + r.Name})
		}
		for _, h := range a.Hooks {
			h.Name = a.ID + "/" + h.Name
			h.Applies = e.scope(a.ID, h.Applies)
			cfg.hooks = append(cfg.hooks, boundHook{automatorID: a.ID, Hook: h})
		}
	}
	return cfg, nil
}

// PrepareReconfigure 在插件集合变更后预计算并准备热切换 Automator 配置.
func (e *Engine) PrepareReconfigure(automators ...Automator) (func(), error) {
	cfg, err := e.buildConfig(automators)
	if err != nil {
		return nil, err
	}
	hs := make([]hook.Hook, 0, len(cfg.hooks))
	for _, bh := range cfg.hooks {
		hs = append(hs, bh.Hook)
	}
	applyHooks, err := e.api.PrepareHooks(hs)
	if err != nil {
		return nil, err
	}
	return func() {
		applyHooks()
		if err := e.api.SubscribeLifecycle(cfg.lifecycle); err != nil {
			slog.Error("automator: subscribe to lifecycle events", "err", err)
		}
		e.config.Store(cfg)
		e.clearCachedTemplates("")
		signal(e.reconfigured)
	}, nil
}

func (e *Engine) scope(automatorID string, extra func(context.Context, hook.Input) bool) func(context.Context, hook.Input) bool {
	return func(ctx context.Context, in hook.Input) bool {
		s, err := e.api.Session(ctx, in.SessionID)
		if err != nil {
			return false
		}
		owner, err := e.rs.OwnerAutomator(ctx, s.RootSessionID)
		if err != nil || owner != automatorID {
			return false
		}
		return extra == nil || extra(ctx, in)
	}
}

func (e *Engine) Register() error {
	if err := e.api.SubscribeLifecycle(e.cfg().lifecycle); err != nil {
		return err
	}
	for _, h := range e.cfg().hooks {
		if err := e.api.RegisterHook(h.Hook); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) RetiredSessions(ctx context.Context) (harness.Retired, error) {
	gone, err := e.rs.GoneSessions(ctx, e.cfg().declared)
	if err != nil {
		return nil, err
	}
	out := harness.Retired{}
	for _, g := range gone {
		if _, err := e.api.Session(ctx, g.SessionID); errors.Is(err, harness.ErrNotFound) {
			continue
		} else if err != nil {
			return nil, err
		}
		out[g.SessionID] = harness.ReadOnlyOrchestratorGone
	}
	return out, nil
}

func (e *Engine) Start(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return harness.ErrClosed
	}
	base, cancel := context.WithCancel(ctx)
	e.st.WatchEvents(func() { signal(e.written) })
	e.cancel = cancel
	e.wg.Go(func() { defer harness.Guard("deliver"); e.deliver(base) })
	e.wg.Go(func() { defer harness.Guard("timer"); e.timerLoop(base) })
	return nil
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (e *Engine) deliver(ctx context.Context) {
	for ctx.Err() == nil {
		var n int
		if e.pass(ctx, "deliver", func() { n = e.deliverBatch(ctx) }) {
			continue
		}
		if n >= eventBatch {
			continue
		}
		wake := time.NewTimer(e.nextHeld())
		select {
		case <-e.written:
		case <-wake.C:
		case <-ctx.Done():
		}
		wake.Stop()
	}
}

func (e *Engine) nextHeld() time.Duration {
	if e.stale {
		return timerRetry
	}
	if len(e.held) == 0 {
		return timerIdle
	}
	wait, now := heldRecheck, time.Now()
	for _, h := range e.held {
		if !h.notBefore.IsZero() {
			wait = min(wait, max(h.notBefore.Sub(now), 0))
		}
	}
	return wait
}

func (e *Engine) deliverBatch(ctx context.Context) int {
	e.stale = false
	evs, err := e.st.Events(ctx, eventBatch+len(e.held))
	if err != nil {
		e.stale = true
		if ctx.Err() == nil {
			slog.Warn("automator: read the event table", "err", err)
		}
		return 0
	}
	now := time.Now()
	blocked := blockers{}
	fresh := 0
	var last int64
	for _, sev := range evs {
		last = sev.ID
		h := e.held[sev.ID]
		if h == nil {
			fresh++
		} else if now.Before(h.notBefore) {
			for tid := range h.teams {
				blocked.until(tid, h.notBefore)
			}
			continue
		}
		out, teams := e.handle(ctx, sev, h, blocked)
		switch out {
		case closing:
			return fresh
		case kept:
			continue
		}
		delete(e.held, sev.ID)
		if err := e.finishEvent(ctx, sev.ID, teams); err != nil {
			e.stale = true
			if ctx.Err() == nil {
				slog.Warn("automator: delete event, handled again next pass", "event", sev.ID, "err", err)
			}
		}
	}
	for id := range e.held {
		if id <= last && !slices.ContainsFunc(evs, func(x session.Event) bool { return x.ID == id }) {
			delete(e.held, id)
		}
	}
	return fresh
}

type outcome int

const (
	delivered outcome = iota
	kept
	closing
)

type target struct {
	rule *boundRule
	tm   runstore.Team
}

// blockers 记录本轮被滞留事件挡住的团队及挡住它的事件最早的重试时刻 (零值表示本轮刚超时, 时刻待 hold 定出).
type blockers map[int64]time.Time

func (b blockers) until(teamID int64, at time.Time) {
	if cur, ok := b[teamID]; !ok || cur.IsZero() || at.Before(cur) {
		b[teamID] = at
	}
}

// earliest 返回 teams 中被挡团队最早的重试时刻; 均未定时返回零值.
func (b blockers) earliest(teams map[int64]bool) time.Time {
	var at time.Time
	for tid := range teams {
		if t := b[tid]; !t.IsZero() && (at.IsZero() || t.Before(at)) {
			at = t
		}
	}
	return at
}

func (t target) key() string { return fmt.Sprintf("%s#%d#%d", t.rule.key, t.tm.ID, t.tm.WorkspaceID) }

// hold 滞留事件: 自身超时按退避定下次重试; 仅因团队被前序事件挡住时, 与挡住它的事件同时重试 (waitUntil),
// 免得每轮都重新路由排在后面的事件.
func (e *Engine) hold(id int64, h *heldEvent, done map[string]bool, teams map[int64]bool, stuck map[string]<-chan struct{}, timedOut bool, waitUntil time.Time) *heldEvent {
	if h == nil {
		h = &heldEvent{}
	}
	h.done, h.teams, h.stuck = done, teams, stuck
	h.notBefore = waitUntil
	if timedOut {
		h.notBefore = time.Now().Add(holdBackoff.Delay(h.timeouts))
		h.timeouts++
	}
	if e.held == nil {
		e.held = map[int64]*heldEvent{}
	}
	e.held[id] = h
	return h
}

// finishEvent 同事务删除已处理事件并清理该事件的缺省去重发送记录 (见 defaultSendKey).
func (e *Engine) finishEvent(ctx context.Context, id int64, teams []int64) error {
	return e.st.InTx(ctx, func(tx *store.Tx) error {
		if err := tx.DeleteEvent(ctx, id); err != nil {
			return err
		}
		return runstore.New(tx.Store).ForgetEventSends(ctx, teams, sendKeyPrefix(id))
	})
}

// handle 投递单条事件, 完成后返回涉及的团队 id 列表供清理缺省发送记录.
func (e *Engine) handle(ctx context.Context, sev session.Event, h *heldEvent, blocked blockers) (outcome, []int64) {
	ev := Event{ID: sev.ID, Source: sev.Source, Kind: sev.Kind, SessionID: sev.SessionID, Payload: sev.Payload, At: sev.CreatedAt}
	deleting := sev.Source == SourceDomain && sev.Kind == event.KindWorkspaceDeleted
	var targets []target
	if !e.persist(ctx, fmt.Sprintf("route event #%d", sev.ID), func() error {
		var err error
		targets, err = e.route(ctx, ev, deleting)
		return err
	}) {
		return closing, nil
	}
	done := map[string]bool{}
	stuck := map[string]<-chan struct{}{}
	if h != nil {
		maps.Copy(done, h.done)
		maps.Copy(stuck, h.stuck)
	}
	waiting := map[int64]bool{}
	timedOut := false
	for _, t := range targets {
		k := t.key()
		if done[k] {
			continue
		}
		if _, ok := blocked[t.tm.ID]; t.tm.ID > 0 && ok {
			waiting[t.tm.ID] = true
			continue
		}
		if running, ok := stuck[k]; ok {
			select {
			case <-running:
				delete(stuck, k)
			default:
				timedOut = true
				waiting[t.tm.ID] = true
				if t.tm.ID > 0 {
					blocked.until(t.tm.ID, time.Time{})
				}
				continue
			}
		}
		out, running := e.deliverTo(ctx, t, ev, deleting)
		switch out {
		case closing:
			return closing, nil
		case kept:
			timedOut = true
			waiting[t.tm.ID] = true
			if running != nil {
				stuck[k] = running
			}
			if t.tm.ID > 0 {
				blocked.until(t.tm.ID, time.Time{})
			}
		default:
			done[k] = true
		}
	}
	if len(waiting) > 0 {
		held := e.hold(sev.ID, h, done, waiting, stuck, timedOut, blocked.earliest(waiting))
		if timedOut {
			for tid := range waiting {
				if tid > 0 {
					blocked.until(tid, held.notBefore)
				}
			}
		}
		return kept, nil
	}
	if deleting {
		if ws, _ := domainTargets(ev); ws > 0 {
			if !e.persist(ctx, fmt.Sprintf("delete teams of workspace #%d", ws), func() error {
				return e.st.InTx(ctx, func(tx *store.Tx) error {
					return runstore.New(tx.Store).DeleteWorkspaceTeams(ctx, ws)
				})
			}) {
				return closing, nil
			}
		}
	}
	var teams []int64
	for _, t := range targets {
		if t.tm.ID > 0 && !slices.Contains(teams, t.tm.ID) {
			teams = append(teams, t.tm.ID)
		}
	}
	return delivered, teams
}

// domainTargets 解析领域事件的目标工作空间与去重后的团队 id (team_id 与 source_team_id).
func domainTargets(ev Event) (workspaceID int64, teamIDs []int64) {
	var p struct {
		WorkspaceID  int64  `json:"workspace_id"`
		TeamID       *int64 `json:"team_id"`
		SourceTeamID *int64 `json:"source_team_id"`
	}
	_ = ev.Decode(&p)
	if p.TeamID != nil && *p.TeamID > 0 {
		teamIDs = append(teamIDs, *p.TeamID)
	}
	if p.SourceTeamID != nil && *p.SourceTeamID > 0 && !slices.Contains(teamIDs, *p.SourceTeamID) {
		teamIDs = append(teamIDs, *p.SourceTeamID)
	}
	return p.WorkspaceID, teamIDs
}

// route 按规则声明顺序解析事件的投递目标.
func (e *Engine) route(ctx context.Context, ev Event, deleting bool) ([]target, error) {
	var rules []*boundRule
	for _, r := range e.cfg().rules {
		if r.matches(ev) && (r.When == nil || e.when(r, ev)) {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return nil, nil
	}
	switch ev.Source {
	case SourceWake, SourceAutomator:
		var p struct {
			TeamID      int64  `json:"team_id"`
			AutomatorID string `json:"automator_id"`
			WorkspaceID int64  `json:"workspace_id"`
		}
		_ = ev.Decode(&p)
		if p.TeamID > 0 {
			tm, err := e.rs.Team(ctx, p.TeamID)
			if errors.Is(err, store.ErrNotFound) {
				return nil, nil
			}
			if err != nil {
				return nil, err
			}
			return pick(rules, tm), nil
		}
		teams, err := e.rs.WorkspaceAutomatorTeams(ctx, p.WorkspaceID, p.AutomatorID)
		if err != nil {
			return nil, err
		}
		var out []target
		for _, tm := range teams {
			out = append(out, pick(rules, tm)...)
		}
		return out, nil
	case SourceHarness:
		tm, _, err := e.teamOfSession(ctx, ev.SessionID)
		if err != nil || tm == nil {
			return nil, err
		}
		return pick(rules, tm), nil
	case SourceDomain:
		ws, teamIDs := domainTargets(ev)
		if ws <= 0 {
			return nil, nil
		}
		return e.byWorkspace(ctx, rules, ws, teamIDs, deleting)
	case SourceTimer:
		var out []target
		for _, r := range rules {
			teams, err := e.rs.AutomatorTeams(ctx, r.automatorID)
			if err != nil {
				return nil, err
			}
			for _, tm := range teams {
				out = append(out, target{rule: r, tm: *tm})
			}
		}
		return out, nil
	}
	return nil, nil
}

func pick(rules []*boundRule, tm *runstore.Team) []target {
	var out []target
	for _, r := range rules {
		if r.automatorID == tm.AutomatorID {
			out = append(out, target{rule: r, tm: *tm})
		}
	}
	return out
}

func (e *Engine) byWorkspace(ctx context.Context, rules []*boundRule, workspaceID int64, teamIDs []int64, deleting bool) ([]target, error) {
	if deleting {
		// workspace.deleted 通知所有订阅 Automator 清理对应工作空间数据.
		teams, err := e.rs.WorkspaceTeams(ctx, workspaceID)
		if err != nil {
			return nil, err
		}
		byAutomator := map[string][]*runstore.Team{}
		for _, tm := range teams {
			byAutomator[tm.AutomatorID] = append(byAutomator[tm.AutomatorID], tm)
		}
		var out []target
		for _, r := range rules {
			if list := byAutomator[r.automatorID]; len(list) > 0 {
				for _, tm := range list {
					out = append(out, target{rule: r, tm: *tm})
				}
			} else {
				out = append(out, target{rule: r, tm: runstore.Team{WorkspaceID: workspaceID, AutomatorID: r.automatorID}})
			}
		}
		return out, nil
	}
	if len(teamIDs) > 0 {
		var out []target
		for _, tid := range teamIDs {
			tm, err := e.rs.Team(ctx, tid)
			if errors.Is(err, store.ErrNotFound) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if tm.WorkspaceID != workspaceID {
				continue
			}
			out = append(out, pick(rules, tm)...)
		}
		return out, nil
	}
	teams, err := e.rs.WorkspaceTeams(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	subscribing := map[string]bool{}
	for _, r := range rules {
		subscribing[r.automatorID] = true
	}
	var out []target
	for _, tm := range teams {
		if subscribing[tm.AutomatorID] {
			out = append(out, pick(rules, tm)...)
		}
	}
	return out, nil
}

func (e *Engine) teamOfSession(ctx context.Context, sessionID int64) (*runstore.Team, runstore.TeamSession, error) {
	tm, owned, err := e.rs.TeamOfSession(ctx, sessionID)
	if err != nil || tm != nil {
		return tm, owned, err
	}
	s, err := e.api.Session(ctx, sessionID)
	if errors.Is(err, harness.ErrNotFound) {
		return nil, runstore.TeamSession{}, nil
	}
	if err != nil {
		return nil, runstore.TeamSession{}, err
	}
	if s.RootSessionID == sessionID || s.RootSessionID <= 0 {
		return nil, runstore.TeamSession{}, nil
	}
	return e.rs.TeamOfSession(ctx, s.RootSessionID)
}

func (e *Engine) deliverTo(ctx context.Context, t target, ev Event, deleting bool) (outcome, <-chan struct{}) {
	var err error
	timeouts := 0
	maxAttempts := deliverRetry.Attempts
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if attempt > 1 && !backoff.Sleep(ctx, deliverRetry.Delay(attempt-2)) {
			return closing, nil
		}
		tm := t.tm
		if tm.ID > 0 {
			cur, rerr := e.rs.Team(ctx, tm.ID)
			if errors.Is(rerr, store.ErrNotFound) {
				return delivered, nil
			}
			if rerr != nil {
				err = rerr
				if ctx.Err() != nil {
					return closing, nil
				}
				slog.Warn("automator: read the team", "rule", t.rule.key, "event", ev.ID, "team", tm.ID, "attempt", attempt, "of", maxAttempts, "err", err)
				continue
			}
			tm = *cur
		}
		rule := e.ruleOf(t.rule.key)
		if rule == nil {
			slog.Info("automator: rule is gone after a plugin reload, event not delivered to it", "rule", t.rule.key, "event", ev.ID)
			return delivered, nil
		}
		if attempt == 1 && ev.Source == SourceWake && tm.Template != "" {
			var p struct {
				TeamID int64 `json:"team_id"`
			}
			if ev.Decode(&p) == nil && p.TeamID > 0 {
				e.notifyTeamActive(ctx, tm)
			}
		}
		var actions []Action
		actions, err = e.invokeRule(ctx, rule, &Scope{e: e, tm: tm, api: e.api, rs: e.rs}, ev)
		if err == nil {
			if deleting {
				if len(actions) > 0 {
					slog.Info("automator: actions returned for workspace.deleted are not run, the workspace is gone", "rule", t.rule.key, "event", ev.ID, "actions", len(actions))
				}
				return delivered, nil
			}
			if err = e.execute(ctx, rule, tm, ev, actions); err == nil {
				return delivered, nil
			}
		}
		if ctx.Err() != nil {
			return closing, nil
		}
		if stuck := (*stuckError)(nil); errors.As(err, &stuck) {
			slog.Warn("automator: delivery still running after its timeout; event held until it returns", "rule", t.rule.key, "event", ev.ID, "team", tm.ID, "err", err)
			return kept, stuck.finished
		}
		if errors.Is(err, ErrActionTimeout) {
			timeouts++
		}
		slog.Warn("automator: delivery failed", "rule", t.rule.key, "event", ev.ID, "team", tm.ID, "workspace", tm.WorkspaceID, "attempt", attempt, "of", maxAttempts, "err", err)
	}
	if timeouts == maxAttempts {
		slog.Warn("automator: every attempt timed out, event held for later", "rule", t.rule.key, "event", ev.ID, "team", t.tm.ID, "attempts", maxAttempts)
		return kept, nil
	}
	slog.Error("automator: delivery failed after every attempt, skipped", "rule", t.rule.key, "event", ev.ID, "team", t.tm.ID, "attempts", maxAttempts, "err", err)
	return delivered, nil
}

func (e *Engine) ruleOf(key string) *boundRule {
	for _, r := range e.cfg().rules {
		if r.key == key {
			return r
		}
	}
	return nil
}

func (e *Engine) invokeRule(ctx context.Context, r *boundRule, s *Scope, ev Event) ([]Action, error) {
	got := make(chan []Action, 1)
	err := e.invoke(ctx, "rule "+r.key, func(c context.Context) error {
		actions, err := r.Do(c, s, ev)
		if err == nil {
			got <- actions
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return <-got, nil
}

func (e *Engine) execute(ctx context.Context, r *boundRule, tm runstore.Team, ev Event, actions []Action) error {
	for i, a := range actions {
		if (a.Type == ActionSend || a.Type == ActionNotifySession) && a.Key == "" {
			a.Key = defaultSendKey(ev.ID, r.key, a)
		}
		what := fmt.Sprintf("rule %s action %d (%s %q)", r.key, i+1, a.Type, a.subject())
		err := e.invoke(ctx, what, func(c context.Context) error {
			return e.act(c, r.automatorID, tm, a)
		})
		switch {
		case err == nil:
		case errors.Is(err, errTeamGone):
			slog.Info("automator: team no longer exists, this and later actions are not run", "team", tm.ID, "action", what, "event", ev.ID)
			return nil
		case backoff.IsPermanent(err):
			slog.Warn("automator: action refused, skipped", "action", what, "event", ev.ID, "team", tm.ID, "err", err)
			if ferr := e.actionFailed(ctx, r, tm, ev, a, err); ferr != nil {
				return fmt.Errorf("%s refused; recording action.failed: %w", what, ferr)
			}
		default:
			return fmt.Errorf("%s: %w", what, err)
		}
	}
	return nil
}

func defaultSendKey(eventID int64, rule string, a Action) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%d\x00%s", a.Label, a.SessionID, a.Text)))
	return fmt.Sprintf("%s%s:%x", sendKeyPrefix(eventID), rule, sum[:8])
}

func sendKeyPrefix(eventID int64) string { return fmt.Sprintf("ocellus:event:%d:", eventID) }

func (e *Engine) actionFailed(ctx context.Context, r *boundRule, tm runstore.Team, ev Event, a Action, cause error) error {
	if ev.Source == SourceAutomator && ev.Kind == KindActionFailed {
		return nil
	}
	if !slices.ContainsFunc(e.cfg().rules, func(x *boundRule) bool { return x.automatorID == r.automatorID && x.On.kind == triggerActionFailed }) {
		return nil
	}
	payload, err := json.Marshal(ActionFailure{
		TeamID: tm.ID, AutomatorID: r.automatorID, WorkspaceID: tm.WorkspaceID, EventID: ev.ID, Rule: r.Name,
		Type: a.Type, Label: a.Label, Key: a.Key, SessionID: a.SessionID, Error: cause.Error(),
	})
	if err != nil {
		return err
	}
	return e.st.AppendEvent(ctx, &session.Event{Source: SourceAutomator, Kind: KindActionFailed, Payload: payload})
}

func (e *Engine) persist(ctx context.Context, what string, fn func() error) bool {
	return backoff.Do(ctx, persistRetry, func(attempt int) error {
		err := fn()
		if err != nil && ctx.Err() == nil {
			slog.Warn("automator: step failed, retrying", "step", what, "retry_in", persistRetry.Delay(attempt), "err", err)
		}
		return err
	}) == nil
}

func (e *Engine) timerLoop(ctx context.Context) {
	last := map[string]time.Time{}
	for ctx.Err() == nil {
		wait := timerRetry
		if e.pass(ctx, "timer", func() { wait = e.tickTimers(ctx, last) }) {
			continue
		}
		sleep := time.NewTimer(wait)
		select {
		case <-sleep.C:
		case <-e.reconfigured:
		case <-ctx.Done():
		}
		sleep.Stop()
	}
}

func (e *Engine) tickTimers(ctx context.Context, last map[string]time.Time) time.Duration {
	wait := timerIdle
	for _, r := range e.cfg().rules {
		if r.On.kind != triggerTimer || ctx.Err() != nil {
			continue
		}
		if err := e.tickTimer(ctx, r, last); err != nil {
			if ctx.Err() == nil {
				slog.Warn("automator: check timer rule", "rule", r.key, "err", err)
			}
			wait = min(wait, timerRetry)
			continue
		}
		wait = min(wait, max(time.Until(last[r.key].Add(r.On.every)), 0))
	}
	return wait
}

func (e *Engine) tickTimer(ctx context.Context, r *boundRule, last map[string]time.Time) error {
	now := time.Now().Truncate(time.Microsecond)
	prev, seen := last[r.key]
	if !seen {
		got, found, err := e.rs.Timer(ctx, r.key)
		if err != nil {
			return err
		}
		if !found {
			if err := e.rs.SetTimer(ctx, r.key, now); err != nil {
				return err
			}
			got = now
		}
		last[r.key], prev = got, got
	}
	if now.Sub(prev) < r.On.every {
		return nil
	}
	on, err := e.rs.AutomatorTeams(ctx, r.automatorID)
	if err != nil {
		return err
	}
	if len(on) == 0 {
		err = e.rs.SetTimer(ctx, r.key, now)
	} else {
		payload, _ := json.Marshal(map[string]int{"missed": max(0, int(now.Sub(prev)/r.On.every)-1)})
		err = e.st.InTx(ctx, func(tx *store.Tx) error {
			if err := tx.AppendEvent(ctx, &session.Event{Source: SourceTimer, Kind: r.key, Payload: payload}); err != nil {
				return err
			}
			return runstore.New(tx.Store).SetTimer(ctx, r.key, now)
		})
	}
	if err == nil {
		last[r.key] = now
	}
	return err
}

func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	e.closed = true
	cancel := e.cancel
	e.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() { e.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		slog.Warn("automator: engine close timed out with actions still running", "err", ctx.Err())
		return ctx.Err()
	}
}

var (
	panicPause = time.Second
	passHook   atomic.Pointer[func(name string)]
)

func (e *Engine) pass(ctx context.Context, name string, fn func()) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			panicked = true
			slog.Error("automator: panic recovered in a pass", "loop", name, "panic", r, "stack", string(debug.Stack()))
			backoff.Sleep(ctx, panicPause)
		}
	}()
	if h := passHook.Load(); h != nil {
		(*h)(name)
	}
	fn()
	return false
}

func (r *boundRule) matches(ev Event) bool {
	switch r.On.kind {
	case triggerHook:
		return ev.Source == SourceHarness && ev.Kind == r.On.hook && (len(r.On.tools) == 0 || slices.Contains(r.On.tools, ev.Tool()))
	case triggerDomain:
		return ev.Source == SourceDomain && ev.Kind == r.On.domain
	case triggerTimer:
		return ev.Source == SourceTimer && ev.Kind == r.key
	case triggerWake:
		return ev.Source == SourceWake && ev.Kind == KindWake
	case triggerActionFailed:
		return ev.Source == SourceAutomator && ev.Kind == KindActionFailed
	}
	return false
}

var ErrActionTimeout = errors.New("action timed out")
var errStillRunning = fmt.Errorf("%w and has not returned since", ErrActionTimeout)

type stuckError struct {
	msg      string
	finished <-chan struct{}
}

func (e *stuckError) Error() string { return e.msg }
func (e *stuckError) Unwrap() error { return errStillRunning }

func (e *Engine) invoke(ctx context.Context, what string, do func(context.Context) error) error {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return harness.ErrClosed
	}
	e.wg.Add(1)
	e.mu.Unlock()
	cctx, cancel := context.WithTimeout(ctx, ruleTimeout)
	defer cancel()
	wait, cancelWait := context.WithTimeout(ctx, ruleTimeout+stuckGrace)
	defer cancelWait()
	finished := make(chan struct{})
	late, err := deadline.Run(wait, func() (bool, error) {
		defer e.wg.Done()
		defer close(finished)
		err := do(cctx)
		return cctx.Err() != nil, err
	}, nil)
	expired := errors.Is(err, deadline.ErrExpired)
	switch {
	case !late && !expired:
		return err
	case ctx.Err() != nil:
		return ctx.Err()
	case expired:
		slog.Warn("automator: call exceeded its deadline and has not returned since", "call", what, "timeout", ruleTimeout, "grace", stuckGrace)
		return &stuckError{msg: fmt.Sprintf("%v: %s exceeded %s", errStillRunning, what, ruleTimeout+stuckGrace), finished: finished}
	}
	slog.Warn("automator: call exceeded its deadline, counted as failed", "call", what, "timeout", ruleTimeout)
	return fmt.Errorf("%w: %s exceeded %s", ErrActionTimeout, what, ruleTimeout)
}

func (e *Engine) when(r *boundRule, ev Event) (ok bool) {
	defer func() {
		if p := recover(); p != nil {
			slog.Warn("automator: rule condition panicked, treated as not met", "rule", r.key, "panic", p)
			ok = false
		}
	}()
	return r.When(ev)
}
