package harness

import (
	"cmp"
	"context"
	"encoding/json"
	"log/slog"
	"slices"

	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

// 会话生命周期上下文机制 (见 @docs/runtime/context.md): 各领域按 Moment 登记贡献, 仅输出自身片段.
// 片段落库携带 loop.Origin 构成账本 (上次压缩以来末次 State), 压缩时清空; 运行时片段排在输入正文前.
// 事件类领域 (EventDomain) 在 PreModelCall 经拉取投递并按送达序号排序.

// Moment 为上下文贡献时机.
type Moment string

const (
	// ContextStart 为会话首轮: 快照领域建基线, 附 SessionStart/SubagentStart 上下文 (每领域独立合成消息, 排在首轮输入前).
	ContextStart Moment = "ContextStart"
	// ContextReset 为压缩之后: 清空账本, 快照重建基线并恢复步骤与已加载 Skill.
	ContextReset Moment = "ContextReset"
	// RoundStart 为后续轮取得执行名额后: 快照对比账本输出差异, 附于首条输入前 (无输入时独立成消息).
	RoundStart Moment = "RoundStart"
	// RoundInput 为每条输入进入一轮时附着的一次性上下文 (@ 引用, hook, 附件, 定时, /loop, 屏幕等).
	RoundInput Moment = "RoundInput"
	// PreModelCall 为每次调模型前: 按送达序号拉取未送达事件 (Ack 与落库同事务), 排在同批输入前.
	PreModelCall Moment = "PreModelCall"
)

// Op 为快照领域单次变更操作 (见 @docs/runtime/context.md); 空值表示无变化跳过.
type Op string

const (
	// Baseline 在账本为空时建立全量基线.
	Baseline Op = "baseline"
	// Delta 输出相对账本的增量变更.
	Delta Op = "delta"
	// Overwrite 以新全量替换既有内容.
	Overwrite Op = "overwrite"
	// Retract 从模型视图剔除该来源早先片段 (见 lifecycle.history) 并重建基线, 仅用于权限与安全收缩.
	Retract Op = "retract"
)

type Occasion struct {
	Moment  Moment
	Session *session.Session
	Role    *role.Role
	Input   *session.Input
	// HookContext 为 ContextStart (SessionStart/SubagentStart) 或 RoundInput (UserPromptSubmit) 附加文本.
	HookContext string
	// ContextWindow 为 ContextReset 时的模型上下文窗口大小 (token).
	ContextWindow int
	// ledger 记录上次压缩以来各来源最新状态, 本次新产出即时写回.
	ledger map[string]json.RawMessage
	// partial 标记 PreModelCall 存在拉取失败的事件类领域, 跳过确认序号推进.
	partial bool
}

func (o *Occasion) known(source string) json.RawMessage { return o.ledger[source] }

// Sub 报告当前会话是否为子会话.
func (o *Occasion) Sub() bool { return o.Session.ParentSessionID != nil }

// fromHuman 报告 RoundInput 是否为人工输入 (仅 user 类型支持 @ 引用与屏幕上下文).
func (o *Occasion) fromHuman() bool { return o.Input.Kind == session.InputUser }

type Contribution struct {
	Parts []loop.Part
	// Op 仅快照类领域设置.
	Op Op
	// State 记于首段 Origin: 快照领域存账本状态 (由生命周期自动填入), 其余领域存控制台展示数据.
	State any
	// Seq 为事件送达序号 (store.RingSession), 用于 PreModelCall 排序.
	Seq int64
	// Ack 在落库事务内确认事件送达; 返回 false 时跳过写入 (无片段事件亦须执行以推进游标).
	Ack func(ctx context.Context, tx *store.Store) (bool, error)
}

// EventDomain 为事件类领域接口: Owed 事务外只读拉取未送达事项, Ack 在落库事务内确认.
type EventDomain interface {
	Owed(ctx context.Context, st *store.Store, sessionID int64) ([]Contribution, error)
	// Discard 在 stop 事务内作废会话未送达事项.
	Discard(ctx context.Context, tx *store.Store, sessionID int64) error
}

// Snapshot 为快照类上下文领域: 账本为空时建基线, 后续轮对比账本输出 Op (Baseline/Delta/Overwrite/Retract 或空跳过), 生命周期将状态记入账本;
// 连续增量须等价于全量.
type Snapshot interface {
	// Now 返回当前状态 (编为 JSON 记入账本); ok 为 false 时跳过且账本不动.
	Now(ctx context.Context, o *Occasion) (state any, ok bool)
	// Diff 对比账本 (known 为 nil 须建基线) 与现状; 仅返回 Op 无 Parts 时写入仅记账的 ledger 片段.
	Diff(known json.RawMessage, now any) Contribution
}

// NamedSnapshot 为装配方注册的带名快照领域 (见 Deps.Snapshots).
type NamedSnapshot struct {
	Name     string
	Snapshot Snapshot
}

type domain interface {
	register(l *lifecycle)
}

type contributor struct {
	domain string
	give   func(ctx context.Context, o *Occasion) Contribution
	events EventDomain
	st     *store.Store
}

type snapshotEntry struct {
	name string
	d    Snapshot
}

type lifecycle struct {
	snapshots []snapshotEntry
	at        map[Moment][]contributor
	discards  []func(ctx context.Context, tx *store.Store, sessionID int64) error
	sources   []string
}

func newLifecycle(domains ...domain) *lifecycle {
	l := &lifecycle{at: map[Moment][]contributor{}}
	for _, d := range domains {
		d.register(l)
	}
	return l
}

func (l *lifecycle) source(name string) {
	if !slices.Contains(l.sources, name) {
		l.sources = append(l.sources, name)
	}
}

func (l *lifecycle) on(m Moment, name string, give func(ctx context.Context, o *Occasion) Contribution) {
	l.source(name)
	l.at[m] = append(l.at[m], contributor{domain: name, give: give})
}

func (l *lifecycle) onSnapshot(name string, d Snapshot) {
	l.source(name)
	l.snapshots = append(l.snapshots, snapshotEntry{name: name, d: d})
}

func (l *lifecycle) onEvents(name string, d EventDomain, st *store.Store) {
	l.source(name)
	l.at[PreModelCall] = append(l.at[PreModelCall], contributor{domain: name, events: d, st: st})
	l.discards = append(l.discards, d.Discard)
}

// ledgerOf 从历史中提取自上次压缩以来各来源的最新状态.
func ledgerOf(hist []session.Message) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	for _, m := range hist {
		var parts []loop.Part
		if json.Unmarshal(m.Parts, &parts) != nil {
			continue
		}
		for _, p := range parts {
			if p.Type == "compaction" {
				clear(out) // 压缩清空账本
			}
			if p.Origin != nil && len(p.Origin.State) > 0 {
				out[p.Origin.Source] = p.Origin.State
			}
		}
	}
	return out
}

// contributions 采集 o.Moment 贡献 (快照领域在前, 时机回调在后, PreModelCall 按 Seq 稳定排序), 标记 Origin 并更新 o.ledger;
// 事件领域读取失败置 o.partial 并跳过.
func (l *lifecycle) contributions(ctx context.Context, o *Occasion) []Contribution {
	if o.ledger == nil || o.Moment == ContextReset {
		o.ledger = map[string]json.RawMessage{}
	}
	var out []Contribution
	if o.Moment == ContextStart || o.Moment == RoundStart || o.Moment == ContextReset {
		for _, s := range l.snapshots {
			now, ok := s.d.Now(ctx, o)
			if !ok {
				continue
			}
			c := s.d.Diff(o.known(s.name), now)
			switch {
			case len(c.Parts) > 0:
			case c.Op == "":
				continue
			default:
				c.Parts = []loop.Part{{Type: "ledger"}} // 无显式文本, 仅写入账本片段
			}
			c.State = now
			out = append(out, l.stamp(o, s.name, c))
		}
	}
	for _, c := range l.at[o.Moment] {
		if c.events != nil {
			owed, err := c.events.Owed(ctx, c.st, o.Session.ID)
			if err != nil {
				slog.Warn("read undelivered events, taken next time", "session", o.Session.ID, "domain", c.domain, "err", err)
				o.partial = true
				continue
			}
			for _, e := range owed {
				if len(e.Parts) > 0 || e.Ack != nil {
					out = append(out, l.stamp(o, c.domain, e))
				}
			}
			continue
		}
		if got := c.give(ctx, o); len(got.Parts) > 0 {
			out = append(out, l.stamp(o, c.domain, got))
		}
	}
	if o.Moment == PreModelCall {
		slices.SortStableFunc(out, func(a, b Contribution) int { return cmp.Compare(a.Seq, b.Seq) })
	}
	return out
}

// stamp 为各段写入 Origin (State 仅附于首段) 并同步更新 o.ledger.
func (l *lifecycle) stamp(o *Occasion, source string, c Contribution) Contribution {
	if len(c.Parts) == 0 {
		return c
	}
	var state json.RawMessage
	if c.State != nil {
		raw, err := json.Marshal(c.State)
		if err != nil {
			slog.Warn("encode a context state", "source", source, "err", err)
		} else {
			state = raw
			o.ledger[source] = raw
		}
	}
	parts := slices.Clone(c.Parts)
	for i := range parts {
		origin := &loop.Origin{Source: source, Op: string(c.Op)}
		if i == 0 {
			origin.State = state
		}
		parts[i].Origin = origin
	}
	c.Parts = parts
	return c
}

// discard 在 stop 事务内作废各事件领域未送达事项并重置事件序号.
func (l *lifecycle) discard(ctx context.Context, tx *store.Store, sessionID int64) error {
	for _, d := range l.discards {
		if err := d(ctx, tx, sessionID); err != nil {
			return err
		}
	}
	return tx.DiscardEvents(ctx, sessionID)
}

func (l *lifecycle) parts(ctx context.Context, o *Occasion) []loop.Part {
	var parts []loop.Part
	for _, c := range l.contributions(ctx, o) {
		parts = append(parts, c.Parts...)
	}
	return parts
}

// withholder 为快照领域可选接口, 在撤回写入前按当前作用域动态屏蔽历史中的越权片段.
type withholder interface {
	withhold(s *session.Session, state json.RawMessage) bool
}

// history 生成模型视图 (保留原始历史): 剔除各来源末次 Retract 前的片段及 withholder 屏蔽片段, 过滤后为空的消息整条省略.
func (l *lifecycle) history(s *session.Session, hist []session.Message) []session.Message {
	decoded, held := l.withheld(s, hist)
	out := make([]session.Message, 0, len(hist))
	for i, m := range hist {
		parts := make([]loop.Part, 0, len(decoded[i]))
		for j, p := range decoded[i] {
			if !held[i][j] {
				parts = append(parts, p)
			}
		}
		switch {
		case len(parts) == len(decoded[i]):
			out = append(out, m)
		case len(parts) > 0:
			m.Parts, _ = json.Marshal(parts)
			out = append(out, m)
		}
	}
	return out
}

// withheld 解码历史片段并标记需从模型视图剔除的索引 (held[i][j]=true).
func (l *lifecycle) withheld(s *session.Session, hist []session.Message) (decoded [][]loop.Part, held [][]bool) {
	withholders := map[string]withholder{}
	for _, e := range l.snapshots {
		if w, ok := e.d.(withholder); ok {
			withholders[e.name] = w
		}
	}
	retracted := map[string]int{} // 来源 -> 末次 Retract 所在消息下标
	decoded = make([][]loop.Part, len(hist))
	for i, m := range hist {
		if json.Unmarshal(m.Parts, &decoded[i]) != nil {
			continue
		}
		for _, p := range decoded[i] {
			if p.Origin != nil && p.Origin.Op == string(Retract) {
				retracted[p.Origin.Source] = i
			}
		}
	}
	held = make([][]bool, len(hist))
	for i := range hist {
		held[i] = make([]bool, len(decoded[i]))
		var whole bool // 当前贡献 (首段带状态, 后续段沿用) 是否被 withholder 屏蔽
		for j, p := range decoded[i] {
			if p.Origin == nil || p.Type == "tool_result" { // tool_result 仅借用 Origin 记账, 结果正文始终保留
				continue
			}
			if at, ok := retracted[p.Origin.Source]; ok && i < at {
				held[i][j] = true
				continue
			}
			w := withholders[p.Origin.Source]
			if w != nil && len(p.Origin.State) > 0 {
				whole = w.withhold(s, p.Origin.State)
			}
			held[i][j] = whole && w != nil
		}
	}
	return decoded, held
}

// contextDomains 定义所有上下文领域的登记顺序 (决定同一时刻的片段顺序; PreModelCall 按送达序号排序).
// RoundInput 顺序为 hooks, skills, peers, attachments, schedules, mentions, loop, screen; ContextReset 为快照后接 steps 与 skills.
func (h *Harness) contextDomains() []domain {
	domains := []domain{
		eventContext{name: "children", events: childNotifications{}, st: h.st},
		eventContext{name: "shells", events: shellNotifications{}, st: h.st},
		eventContext{name: "monitor", events: monitorDomain{workspaces: h.workspaces}, st: h.st},
	}
	domains = append(domains,
		environmentContext{h: h},
		projectContext{h: h},
		memoryContext{memories: h.memories},
		skillListingContext{h: h},
		toolsContext{h: h},
		mcpContext{h: h},
		pluginMentionsContext{h: h},
	)
	for _, d := range h.snapshots {
		domains = append(domains, snapshotContext(d))
	}
	return append(domains,
		hookContext{},
		stepsContext{st: h.st},
		skillContext{catalog: h.catalog, st: h.st},
		peerContext{},
		attachmentContext{},
		scheduleContext{},
		mentionContext{plugins: h.plugins, workspaces: h.workspaces, budget: h.cfg().MaxToolOutput},
		loopContext{},
		screenContext{},
	)
}

type snapshotContext NamedSnapshot

func (c snapshotContext) register(l *lifecycle) { l.onSnapshot(c.Name, c.Snapshot) }

// Sources 按登记顺序返回全部片段来源名 (末尾附 loop.SourceOutputLimit), 与控制台来源表对应.
func (h *Harness) Sources() []string {
	return append(slices.Clone(h.life.sources), loop.SourceOutputLimit)
}

type eventContext struct {
	name   string
	events EventDomain
	st     *store.Store
}

func (c eventContext) register(l *lifecycle) { l.onEvents(c.name, c.events, c.st) }
