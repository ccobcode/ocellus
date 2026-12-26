// Package journal 维护业务流水与出箱队列：写入经 Writer.InTx 同事务落库并生成订阅待投递行，提交后通知进程内 Bus。
package journal

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Kind 为全仓统一的实体种类（同时作为变更流 what 字段）。
type Kind string

const (
	KindOrganization      Kind = "organization"
	KindExclusion         Kind = "exclusion"
	KindMCPToken          Kind = "mcp_token"
	KindNetwork           Kind = "network"
	KindHost              Kind = "host"
	KindAsset             Kind = "asset"
	KindPath              Kind = "path"
	KindFingerprint       Kind = "fingerprint"
	KindFingerprintIntake Kind = "fingerprint_intake"
	KindSurvey            Kind = "survey"
	KindSurveyDerivation  Kind = "survey_derivation"
	KindNode              Kind = "node"
	KindProbe             Kind = "probe"
	KindProbeRule         Kind = "probe_rule"
	KindProbeSettings     Kind = "probe_settings"
	KindBridge            Kind = "bridge"
	KindResource          Kind = "resource"
	KindFinding           Kind = "finding"
	KindExpkitRule        Kind = "expkit_rule"
	KindExpkitIntake      Kind = "expkit_intake"
	KindBrowserSession    Kind = "browser_session"

	KindNotificationChannel Kind = "notification_channel"
)

var kinds = map[Kind]bool{
	KindOrganization: true, KindExclusion: true, KindMCPToken: true, KindNetwork: true, KindHost: true, KindAsset: true, KindPath: true,
	KindFingerprint: true, KindFingerprintIntake: true, KindSurvey: true, KindSurveyDerivation: true, KindNode: true,
	KindProbe: true, KindProbeRule: true,
	KindProbeSettings: true, KindBridge: true, KindResource: true, KindFinding: true, KindExpkitRule: true,
	KindExpkitIntake: true, KindBrowserSession: true, KindNotificationChannel: true,
}

// Op 为流水操作词（<Kind>.<Op>）；动作类操作仅审计留痕，状态变更类驱动订阅投递。
type Op string

const (
	OpCreated Op = "created"
	OpUpdated Op = "updated"
	OpDeleted Op = "deleted"

	OpJoined   Op = "joined"   // 主机成为组织成员
	OpSourced  Op = "sourced"  // 组织成员的来源条目更新
	OpLeft     Op = "left"     // 主机移出组织成员
	OpMerged   Op = "merged"   // 平面或主机被归并
	OpAssigned Op = "assigned" // 无主平面划给组织
	OpReleased Op = "released" // 平面置为无主；释放浏览器接管租约

	OpStarted      Op = "started"
	OpReported     Op = "reported" // 节点回报测绘结果
	OpFinished     Op = "finished"
	OpRevoked      Op = "revoked"
	OpClaimed      Op = "claimed"
	OpRequeued     Op = "requeued"
	OpRerouted     Op = "rerouted"
	OpTokenRotated Op = "token_rotated"

	OpApproved      Op = "approved"
	OpRejected      Op = "rejected"
	OpInstalled     Op = "installed"
	OpStatusChanged Op = "status_changed"

	OpOpened     Op = "opened"
	OpWoken      Op = "woken"
	OpHibernated Op = "hibernated"
	OpClosed     Op = "closed"
	OpTakenOver  Op = "taken_over" // 操作员接管浏览器会话
	OpNavigated  Op = "navigated"  // 浏览器导航且持久状态变化

	OpValueRead Op = "value_read"
	OpTokenRead Op = "token_read"
	OpTested    Op = "tested"
	OpRan       Op = "ran"
	OpDryRan    Op = "dry_ran"
	OpEvaluated Op = "evaluated"
	OpExported  Op = "exported"
	OpVisited   Op = "visited" // 浏览器导航且持久状态不变
)

// ops 为操作词表，值为 true 表示动作类操作。
var ops = map[Op]bool{
	OpCreated: false, OpUpdated: false, OpDeleted: false,
	OpJoined: false, OpSourced: false, OpLeft: false, OpMerged: false, OpAssigned: false, OpReleased: false,
	OpStarted: false, OpReported: false, OpFinished: false, OpRevoked: false, OpClaimed: false, OpRequeued: false, OpRerouted: false, OpTokenRotated: false,
	OpApproved: false, OpRejected: false, OpInstalled: false, OpStatusChanged: false,
	OpOpened: false, OpWoken: false, OpHibernated: false, OpClosed: false, OpTakenOver: false, OpNavigated: false,
	OpValueRead: true, OpTokenRead: true, OpTested: true, OpRan: true, OpDryRan: true, OpEvaluated: true, OpExported: true, OpVisited: true,
}

// Action 为 true 的操作仅审计留痕：逐条记录，不在事务内合并，不路由给订阅者与变更流。
func (o Op) Action() bool { return ops[o] }

func (o Op) verb() bool {
	return o != OpCreated && o != OpUpdated && o != OpDeleted && !o.Action()
}

// 组织成员条目的来源标识，仅记录于流水的 detail.origin。
const (
	OriginRegister        = "register"
	OriginSurvey          = "survey"
	OriginResolve         = "resolve"
	OriginDerive          = "derive"
	OriginFindingRef      = "finding_ref"
	OriginResourceRef     = "resource_ref"
	OriginAsset           = "asset"
	OriginProbeAnchor     = "probe_anchor"
	OriginProbeDiscovered = "probe_discovered"
	OriginNetworkAssign   = "network_assign"
)

const maxDetail = 16 << 10

// Entry 为一条流水记录（OrganizationID=0 表示全局）；Detail 仅记录字段名 secret，禁止写入明文密钥。
type Entry struct {
	OrganizationID int64
	Kind           Kind
	EntityID       string
	Op             Op
	Actor          Actor
	Detail         map[string]any
}

func ID(id int64) string { return strconv.FormatInt(id, 10) }

// Committed 为已提交流水条目；Detail 经 JSON 归一化（数字为 float64），Subscribers 为未投递完成的订阅者。
type Committed struct {
	ID          int64
	CreatedAt   time.Time
	Entry       Entry
	Subscribers []string
}

// Route 定义持久订阅者的出箱路由（跳过动作类操作）：Match 命中时同事务写入待投递行。
// 全局条目（OrganizationID=0）且配置了 Audience 时，按 Audience 在当前事务中解析的组织列表展开投递。
type Route struct {
	Subscriber string
	Match      func(Entry) bool
	Audience   func(ctx context.Context, tx *Tx, entries []Entry) ([][]int64, error)
}

// Bus 在事务提交后同步接收按 ID 升序排列的条目，实现须非阻塞。
type Bus interface {
	Committed(entries []Committed)
}

type Writer struct {
	db     *sql.DB
	routes []Route
	bus    Bus
}

// NewWriter 创建写入端（routes 订阅者名须唯一）；bus 可为 nil（如 CLI），待投递行由服务端兜底扫描拾取。
func NewWriter(db *sql.DB, routes []Route, bus Bus) *Writer {
	seen := map[string]bool{}
	for _, r := range routes {
		if r.Subscriber == "" || r.Match == nil || seen[r.Subscriber] {
			panic(fmt.Sprintf("journal: invalid or duplicate route %q", r.Subscriber))
		}
		seen[r.Subscriber] = true
	}
	return &Writer{db: db, routes: routes, bus: bus}
}

// Tx 封装事务连接与待提交的流水缓冲；跨领域事务端口统一接收 *Tx 以共享流水记录。
type Tx struct {
	*sql.Tx
	entries []Entry
	err     error
}

// InTx 在单个数据库事务内执行 fn，提交前同事务落库流水与待投递行，提交后通知 Bus；任一步失败整体回滚。
func (w *Writer) InTx(ctx context.Context, fn func(tx *Tx) error) error {
	sqlTx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = sqlTx.Rollback()
		}
	}()
	tx := &Tx{Tx: sqlTx}
	if err := fn(tx); err != nil {
		return err
	}
	if tx.err != nil {
		return tx.err
	}
	committed, err := w.write(ctx, tx)
	if err != nil {
		return err
	}
	done = true
	if err := sqlTx.Commit(); err != nil {
		return err
	}
	if len(committed) > 0 && w.bus != nil {
		w.bus.Committed(committed)
	}
	return nil
}

// Record 校验并缓冲一条流水（非法条目将导致 InTx 回滚）；动作类逐条保留，同实体的状态改动在事务内按生命周期合并
// （created 吸收 updated，同事务新建后删除抵消，updated 与业务动词合并为该动词）。
func (tx *Tx) Record(e Entry) {
	if tx.err != nil {
		return
	}
	if err := e.normalize(); err != nil {
		tx.err = err
		return
	}
	if e.Op.Action() {
		tx.entries = append(tx.entries, e)
		return
	}
	// life 是这个实体在本事务里最近一次 deleted 之后的状态条目。
	var life []int
	for i, p := range tx.entries {
		if p.Op.Action() || p.OrganizationID != e.OrganizationID || p.Kind != e.Kind || p.EntityID != e.EntityID {
			continue
		}
		if p.Op == OpDeleted {
			life = nil
			continue
		}
		life = append(life, i)
	}
	if e.Op == OpDeleted {
		created := slices.ContainsFunc(life, func(i int) bool { return tx.entries[i].Op == OpCreated })
		tx.entries = without(tx.entries, life)
		if !created {
			tx.entries = append(tx.entries, e)
		}
		return
	}
	if len(life) == 0 {
		tx.entries = append(tx.entries, e)
		return
	}
	last := &tx.entries[life[len(life)-1]]
	switch {
	case last.Op == e.Op, last.Op == OpCreated && e.Op == OpUpdated, last.Op.verb() && e.Op == OpUpdated:
		last.Detail = mergeDetail(last.Detail, e.Detail)
	case last.Op == OpUpdated && e.Op.verb():
		last.Op = e.Op
		last.Detail = mergeDetail(last.Detail, e.Detail)
	default:
		tx.entries = append(tx.entries, e)
	}
}

// normalize 校验字段并将 Detail 经 JSON 往返归一化，与读库形态一致。
func (e *Entry) normalize() error {
	switch {
	case !kinds[e.Kind]:
		return fmt.Errorf("journal: unknown kind %q", e.Kind)
	case !opKnown(e.Op):
		return fmt.Errorf("journal: unknown op %q for %s", e.Op, e.Kind)
	case strings.TrimSpace(e.EntityID) == "":
		return fmt.Errorf("journal: %s %s without an entity id", e.Kind, e.Op)
	case !e.Actor.Valid():
		return fmt.Errorf("journal: %s %s with an invalid actor %+v", e.Kind, e.Op, e.Actor)
	}
	raw, err := json.Marshal(e.Detail)
	if err != nil {
		return fmt.Errorf("journal: encode the detail of %s %s: %w", e.Kind, e.Op, err)
	}
	var d map[string]any
	if err := json.Unmarshal(raw, &d); err != nil {
		return fmt.Errorf("journal: decode the detail of %s %s: %w", e.Kind, e.Op, err)
	}
	if d == nil {
		d = map[string]any{}
	}
	e.Detail = d
	return nil
}

func opKnown(o Op) bool {
	_, ok := ops[o]
	return ok
}

func without(entries []Entry, drop []int) []Entry {
	if len(drop) == 0 {
		return entries
	}
	out := entries[:0:0]
	for i, e := range entries {
		if !slices.Contains(drop, i) {
			out = append(out, e)
		}
	}
	return out
}

// mergeDetail 合并同一实体先后两次改动的细节：列表取并集，from 留第一次的，对象逐键合并，别的取后一次的。
func mergeDetail(prev, next map[string]any) map[string]any {
	out := maps.Clone(prev)
	if out == nil {
		out = map[string]any{}
	}
	for k, nv := range next {
		pv, ok := out[k]
		if !ok {
			out[k] = nv
			continue
		}
		pl, plist := pv.([]any)
		nl, nlist := nv.([]any)
		pm, pmap := pv.(map[string]any)
		nm, nmap := nv.(map[string]any)
		switch {
		case plist && nlist:
			out[k] = union(pl, nl)
		case k == "from":
		case pmap && nmap:
			out[k] = mergeDetail(pm, nm)
		default:
			out[k] = nv
		}
	}
	return out
}

func union(a, b []any) []any {
	out := slices.Clone(a)
	seen := map[string]bool{}
	for _, v := range a {
		k, _ := json.Marshal(v)
		seen[string(k)] = true
	}
	for _, v := range b {
		k, _ := json.Marshal(v)
		if !seen[string(k)] {
			seen[string(k)] = true
			out = append(out, v)
		}
	}
	return out
}

func (w *Writer) write(ctx context.Context, tx *Tx) ([]Committed, error) {
	n := len(tx.entries)
	if n == 0 {
		return nil, nil
	}
	orgs, teams := make([]int64, n), make([]int64, n)
	kindCol, entityCol, opCol, actorKinds, actorIDs, labels, details := make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n), make([]string, n)
	for i, e := range tx.entries {
		raw, err := json.Marshal(e.Detail)
		if err != nil {
			return nil, fmt.Errorf("journal: encode the detail of %s %s: %w", e.Kind, e.Op, err)
		}
		if len(raw) > maxDetail {
			return nil, fmt.Errorf("journal: the detail of %s %s %s is %d bytes, over the %d limit", e.Kind, e.EntityID, e.Op, len(raw), maxDetail)
		}
		orgs[i], kindCol[i], entityCol[i], opCol[i] = e.OrganizationID, string(e.Kind), e.EntityID, string(e.Op)
		actorKinds[i], actorIDs[i], teams[i], labels[i], details[i] = string(e.Actor.Kind), e.Actor.ID, e.Actor.TeamID, e.Actor.Label, string(raw)
	}
	// 编号在插入时按 ORDER BY 的顺序逐行取自序列，同一语句里递增：升序排好的编号与条目一一对应。
	rows, err := tx.QueryContext(ctx, `
		INSERT INTO journal (organization_id, kind, entity_id, op, actor_kind, actor_id, actor_team_id, actor_label, detail)
		SELECT u_org, u_kind, u_entity, u_op, u_akind, u_aid, u_ateam, u_alabel, u_detail::jsonb
		FROM unnest($1::bigint[], $2::text[], $3::text[], $4::text[], $5::text[], $6::text[], $7::bigint[], $8::text[], $9::text[])
			WITH ORDINALITY AS u(u_org, u_kind, u_entity, u_op, u_akind, u_aid, u_ateam, u_alabel, u_detail, u_ord)
		ORDER BY u_ord
		RETURNING id, created_at`,
		orgs, kindCol, entityCol, opCol, actorKinds, actorIDs, teams, labels, details)
	if err != nil {
		return nil, fmt.Errorf("journal: insert entries: %w", err)
	}
	type inserted struct {
		id int64
		at time.Time
	}
	var got []inserted
	for rows.Next() {
		var r inserted
		if err := rows.Scan(&r.id, &r.at); err != nil {
			rows.Close()
			return nil, err
		}
		got = append(got, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, fmt.Errorf("journal: insert entries: %w", err)
	}
	if len(got) != n {
		return nil, fmt.Errorf("journal: inserted %d entries, want %d", len(got), n)
	}
	slices.SortFunc(got, func(a, b inserted) int { return cmp.Compare(a.id, b.id) })
	out := make([]Committed, n)
	for i, e := range tx.entries {
		out[i] = Committed{ID: got[i].id, CreatedAt: got[i].at, Entry: e}
	}
	var subs []string
	var subOrgs, subEntries []int64
	for _, r := range w.routes {
		var global []int
		for i, e := range tx.entries {
			if e.Op.Action() || !r.Match(e) {
				continue
			}
			if e.OrganizationID == 0 && r.Audience != nil {
				global = append(global, i)
				continue
			}
			out[i].Subscribers = append(out[i].Subscribers, r.Subscriber)
			subs, subOrgs, subEntries = append(subs, r.Subscriber), append(subOrgs, e.OrganizationID), append(subEntries, got[i].id)
		}
		if len(global) == 0 {
			continue
		}
		picked := make([]Entry, len(global))
		for k, i := range global {
			picked[k] = tx.entries[i]
		}
		orgs, err := r.Audience(ctx, tx, picked)
		if err != nil {
			return nil, fmt.Errorf("journal: choose the organizations of %s: %w", r.Subscriber, err)
		}
		if len(orgs) != len(global) {
			return nil, fmt.Errorf("journal: %s chose organizations for %d entries, want %d", r.Subscriber, len(orgs), len(global))
		}
		for k, i := range global {
			to := slices.DeleteFunc(slices.Compact(slices.Sorted(slices.Values(orgs[k]))), func(org int64) bool { return org <= 0 })
			for _, org := range to {
				subs, subOrgs, subEntries = append(subs, r.Subscriber), append(subOrgs, org), append(subEntries, got[i].id)
			}
			if len(to) > 0 {
				out[i].Subscribers = append(out[i].Subscribers, r.Subscriber)
			}
		}
	}
	if len(subs) > 0 {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO journal_deliveries (subscriber, organization_id, journal_id)
			SELECT * FROM unnest($1::text[], $2::bigint[], $3::bigint[])`, subs, subOrgs, subEntries); err != nil {
			return nil, fmt.Errorf("journal: insert deliveries: %w", err)
		}
	}
	return out, nil
}

// Query 为流水查询条件（零值不筛），按 ID 升序返回，Limit 缺省 200 上限 1000。
type Query struct {
	OrganizationID int64
	Kind           Kind
	EntityID       string
	AfterID        int64
	Limit          int
}

// LatestAt 返回各组织最近一条流水的 UTC 时间（无流水的组织不包含在结果中）。
func (w *Writer) LatestAt(ctx context.Context, organizationIDs []int64) (map[int64]time.Time, error) {
	out := map[int64]time.Time{}
	if len(organizationIDs) == 0 {
		return out, nil
	}
	rows, err := w.db.QueryContext(ctx, `
		SELECT o.id, j.created_at FROM unnest($1::bigint[]) AS o(id)
		CROSS JOIN LATERAL (SELECT created_at FROM journal WHERE organization_id = o.id ORDER BY id DESC LIMIT 1) j`, organizationIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at.UTC()
	}
	return out, rows.Err()
}

func (w *Writer) Entries(ctx context.Context, q Query) ([]Committed, error) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		args = append(args, v)
		conds = append(conds, fmt.Sprintf(cond, len(args)))
	}
	if q.OrganizationID > 0 {
		add("j.organization_id = $%d", q.OrganizationID)
	}
	if q.Kind != "" {
		add("j.kind = $%d", string(q.Kind))
	}
	if q.EntityID != "" {
		add("j.entity_id = $%d", q.EntityID)
	}
	if q.AfterID > 0 {
		add("j.id > $%d", q.AfterID)
	}
	where := ""
	if len(conds) > 0 {
		where = "WHERE " + strings.Join(conds, " AND ")
	}
	limit := q.Limit
	if limit <= 0 {
		limit = 200
	}
	args = append(args, min(limit, 1000))
	rows, err := w.db.QueryContext(ctx, `
		SELECT `+entryCols+`,
			COALESCE((SELECT string_agg(DISTINCT d.subscriber, ',' ORDER BY d.subscriber) FROM journal_deliveries d WHERE d.journal_id = j.id), '')
		FROM journal j `+where+` ORDER BY j.id LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Committed
	for rows.Next() {
		var subs string
		c, err := scanEntry(rows.Scan, &subs)
		if err != nil {
			return nil, err
		}
		if subs != "" {
			c.Subscribers = strings.Split(subs, ",")
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// entryCols 列顺序须与 scanEntry 一致（表别名 j）。
const entryCols = `j.id, j.organization_id, j.kind, j.entity_id, j.op, j.actor_kind, j.actor_id, j.actor_team_id, j.actor_label, j.detail, j.created_at`

func scanEntry(scan func(...any) error, extra ...any) (Committed, error) {
	var c Committed
	var kind, op, actorKind string
	var detail []byte
	dest := append([]any{&c.ID, &c.Entry.OrganizationID, &kind, &c.Entry.EntityID, &op, &actorKind, &c.Entry.Actor.ID,
		&c.Entry.Actor.TeamID, &c.Entry.Actor.Label, &detail, &c.CreatedAt}, extra...)
	if err := scan(dest...); err != nil {
		return Committed{}, err
	}
	c.Entry.Kind, c.Entry.Op, c.Entry.Actor.Kind = Kind(kind), Op(op), ActorKind(actorKind)
	if err := json.Unmarshal(detail, &c.Entry.Detail); err != nil {
		return Committed{}, fmt.Errorf("journal: decode the detail of entry %d: %w", c.ID, err)
	}
	return c, nil
}
