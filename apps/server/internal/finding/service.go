package finding

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var ErrConflict = errors.New("finding conflict")

var ErrForbidden = errors.New("finding write reserved for operators")

type Error struct {
	Err    error
	Status int
	Key    string
	Args   map[string]any
	Msg    string
}

func (e Error) Error() string                      { return e.Msg }
func (e Error) Unwrap() error                      { return e.Err }
func (e Error) HTTPStatus() int                    { return e.Status }
func (e Error) ErrorKey() (string, map[string]any) { return e.Key, e.Args }

type Organizations interface {
	Exists(ctx context.Context, id int64) (bool, error)
}

type Ref struct {
	AssetID int64
	HostID  int64
	Skipped string
}

type Assets interface {
	// ResolveRefTx 在调用方事务内解析受影响目标并按需准入组织或补录观测；被排除或不可入时在 Ref.Skipped 返回原因。
	ResolveRefTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, org int64, ref string) (Ref, error)
}

type Rules interface {
	HasRule(id string) bool
}

type Deps struct {
	Organizations Organizations
	Assets        Assets
	Rules         Rules
}

type Service struct {
	store *store
	w     *journal.Writer
	deps  Deps
}

func NewService(db *sql.DB, w *journal.Writer, deps Deps) *Service {
	if w == nil || deps.Organizations == nil || deps.Assets == nil || deps.Rules == nil {
		panic("finding: NewService needs the journal writer and every port")
	}
	return &Service{store: newStore(db), w: w, deps: deps}
}

// 状态流转权限表：bySession 允许会话与操作员流转，byOperator 仅允许操作员流转，缺省组合为非法流转（409）。
const (
	bySession = iota + 1
	byOperator
)

var transitions = map[string]map[string]int{
	"draft":          {"confirmed": bySession, "false_positive": bySession},
	"confirmed":      {"dispatched": byOperator, "fixed": byOperator, "accepted": byOperator, "false_positive": byOperator},
	"dispatched":     {"confirmed": byOperator, "retesting": byOperator, "fixed": byOperator, "accepted": byOperator, "false_positive": byOperator},
	"retesting":      {"dispatched": byOperator, "fixed": byOperator, "accepted": byOperator, "false_positive": byOperator},
	"fixed":          {"confirmed": byOperator, "retesting": byOperator},
	"accepted":       {"confirmed": byOperator, "dispatched": byOperator, "fixed": byOperator},
	"false_positive": {"confirmed": byOperator},
}

func checkTransition(from, to string, actor journal.Actor) error {
	args := map[string]any{"from": from, "to": to}
	switch transitions[from][to] {
	case bySession:
		return nil
	case byOperator:
		if actor.Operator() {
			return nil
		}
		return Error{Err: ErrForbidden, Status: http.StatusForbidden, Key: "finding.transitionReserved", Args: args,
			Msg: fmt.Sprintf("only an operator can move a finding from %s to %s", from, to)}
	}
	return Error{Err: ErrConflict, Status: http.StatusConflict, Key: "finding.transition", Args: args,
		Msg: fmt.Sprintf("a finding cannot move from %s to %s", from, to)}
}

// NewInput 为漏洞创建参数：操作员可指定 draft/confirmed（默认 confirmed），会话固定为 draft。
type NewInput struct {
	OrganizationID   int64    `json:"organization_id"`
	Title            string   `json:"title"`
	Severity         string   `json:"severity"`
	Category         string   `json:"category"`
	Summary          string   `json:"summary"`
	BodyMD           string   `json:"body_md"`
	Boundaries       string   `json:"boundaries"`
	DerivationReason string   `json:"derivation_reason"`
	ExpkitRuleID     string   `json:"expkit_rule_id"`
	Status           string   `json:"status"`
	Remark           string   `json:"remark"`
	AssetRefs        []string `json:"asset_refs"`
	BasisRefs        []string `json:"basis_refs"`
	ConcludeRefs     []string `json:"conclude_refs"`
}

type Skip struct {
	Ref    string `json:"ref"`
	Reason string `json:"reason"`
}

type Result struct {
	Finding Finding `json:"finding"`
	Skipped []Skip  `json:"skipped,omitempty"`
}

func normSeverity(v string) (string, error) {
	sev := strings.ToLower(strings.TrimSpace(v))
	if !slices.Contains(Severities, sev) {
		return "", invalidf("severity must be one of %s", strings.Join(Severities, ", "))
	}
	return sev, nil
}

func normCategory(v string) (string, error) {
	cat := strings.ToLower(strings.TrimSpace(v))
	if !slices.Contains(Categories, cat) {
		return "", invalidf("category must be one of %s", strings.Join(Categories, ", "))
	}
	return cat, nil
}

func cleanRefs(refs []string) []string {
	out := []string{}
	for _, r := range refs {
		if r = strings.TrimSpace(r); r != "" && !slices.Contains(out, r) {
			out = append(out, r)
		}
	}
	return out
}

func (s *Service) checkRule(id string) error {
	if id != "" && !s.deps.Rules.HasRule(id) {
		return Error{Err: ErrInvalid, Status: http.StatusBadRequest, Key: "finding.ruleNotInstalled", Args: map[string]any{"rule": id},
			Msg: fmt.Sprintf("expkit rule %q is not installed", id)}
	}
	return nil
}

func (s *Service) resolveRefs(ctx context.Context, tx *journal.Tx, actor journal.Actor, org int64, refs []string) ([]int64, []int64, []Skip, error) {
	assets, hosts, skipped := []int64{}, []int64{}, []Skip(nil)
	for _, ref := range cleanRefs(refs) {
		r, err := s.deps.Assets.ResolveRefTx(ctx, tx, actor, org, ref)
		if err != nil {
			return nil, nil, nil, err
		}
		switch {
		case r.Skipped != "":
			skipped = append(skipped, Skip{Ref: ref, Reason: r.Skipped})
		case r.AssetID > 0:
			if !slices.Contains(assets, r.AssetID) {
				assets = append(assets, r.AssetID)
			}
		case r.HostID > 0:
			if !slices.Contains(hosts, r.HostID) {
				hosts = append(hosts, r.HostID)
			}
		}
	}
	return assets, hosts, skipped, nil
}

// Create 在单事务内解析受影响目标并创建漏洞（被排除或不可入的目标记入 Skipped）。
func (s *Service) Create(ctx context.Context, actor journal.Actor, scope int64, in NewInput) (Result, error) {
	org := in.OrganizationID
	if scope > 0 {
		if org != 0 && org != scope {
			return Result{}, invalidf("organization_id %d is outside the scope of organization %d", org, scope)
		}
		org = scope
	}
	if org <= 0 {
		return Result{}, invalidf("organization_id is required")
	}
	title := strings.TrimSpace(in.Title)
	if title == "" {
		return Result{}, invalidf("title cannot be empty")
	}
	sev, err := normSeverity(cmp.Or(strings.TrimSpace(in.Severity), "medium"))
	if err != nil {
		return Result{}, err
	}
	cat, err := normCategory(cmp.Or(strings.TrimSpace(in.Category), "other"))
	if err != nil {
		return Result{}, err
	}
	status := strings.ToLower(strings.TrimSpace(in.Status))
	switch {
	case !actor.Operator() && status != "" && status != "draft":
		return Result{}, Error{Err: ErrForbidden, Status: http.StatusForbidden, Key: "finding.transitionReserved", Args: map[string]any{"from": "", "to": status},
			Msg: "a session records a finding as a draft"}
	case !actor.Operator():
		status = "draft"
	case status == "":
		status = "confirmed"
	case status != "draft" && status != "confirmed":
		return Result{}, invalidf("a finding starts as draft or confirmed; later states are reached through transitions")
	}
	ruleID := strings.TrimSpace(in.ExpkitRuleID)
	if err := s.checkRule(ruleID); err != nil {
		return Result{}, err
	}
	if ok, err := s.deps.Organizations.Exists(ctx, org); err != nil {
		return Result{}, err
	} else if !ok {
		return Result{}, Error{Err: ErrNotFound, Status: http.StatusNotFound, Key: "organization.notFound", Msg: fmt.Sprintf("organization %d not found", org)}
	}
	var res Result
	err = s.w.InTx(ctx, func(tx *journal.Tx) error {
		assets, hosts, skipped, err := s.resolveRefs(ctx, tx, actor, org, in.AssetRefs)
		if err != nil {
			return err
		}
		f, err := scanFinding(tx.QueryRowContext(ctx, `
			INSERT INTO findings (
				organization_id, title, severity, category, summary, body_md, boundaries, derivation_reason, expkit_rule_id,
				asset_ids, host_ids, status, remark
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			RETURNING `+selectCols,
			org, title, sev, cat, strings.TrimSpace(in.Summary), strings.TrimSpace(in.BodyMD), strings.TrimSpace(in.Boundaries),
			strings.TrimSpace(in.DerivationReason), ruleID, assets, hosts, status, strings.TrimSpace(in.Remark)).Scan)
		if err != nil {
			return err
		}
		f.Key = fmt.Sprintf("finding:%d", f.ID)
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET key = $2 WHERE id = $1`, f.ID, f.Key); err != nil {
			return err
		}
		detail := map[string]any{"status": status, "asset_ids": assets, "host_ids": hosts}
		if basis, concludes := cleanRefs(in.BasisRefs), cleanRefs(in.ConcludeRefs); len(basis) > 0 || len(concludes) > 0 {
			detail["refs"] = map[string]any{"basis": basis, "concludes": concludes}
		}
		if len(skipped) > 0 {
			detail["skipped"] = skipped
		}
		tx.Record(journal.Entry{OrganizationID: org, Kind: journal.KindFinding, EntityID: journal.ID(f.ID), Op: journal.OpCreated, Actor: actor, Detail: detail})
		res = Result{Finding: f, Skipped: skipped}
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

type Patch struct {
	Title            *string   `json:"title"`
	Severity         *string   `json:"severity"`
	Category         *string   `json:"category"`
	Summary          *string   `json:"summary"`
	BodyMD           *string   `json:"body_md"`
	Boundaries       *string   `json:"boundaries"`
	DerivationReason *string   `json:"derivation_reason"`
	ExpkitRuleID     *string   `json:"expkit_rule_id"`
	Status           *string   `json:"status"`
	Remark           *string   `json:"remark"`
	AssetRefs        *[]string `json:"asset_refs"`
}

const maxRemarkDetail = 2000

func (s *Service) lockRow(ctx context.Context, tx *journal.Tx, scope, id int64) (Finding, error) {
	f, err := scanFinding(tx.QueryRowContext(ctx, `SELECT `+selectCols+` FROM findings
		WHERE id = $1 AND deleted_at IS NULL AND ($2 = 0 OR organization_id = $2) FOR UPDATE`, id, scope).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Finding{}, ErrNotFound
	}
	return f, err
}

func sameSet(a, b []int64) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}

// Update 按补丁更新漏洞（无变更时空操作）；状态变化按流转表校验并记 status_changed，否则记 updated。
func (s *Service) Update(ctx context.Context, actor journal.Actor, scope, id int64, p Patch) (Finding, []Skip, error) {
	var sev, cat, status string
	var err error
	if p.Title != nil && strings.TrimSpace(*p.Title) == "" {
		return Finding{}, nil, invalidf("title cannot be empty")
	}
	if p.Severity != nil {
		if sev, err = normSeverity(*p.Severity); err != nil {
			return Finding{}, nil, err
		}
	}
	if p.Category != nil {
		if cat, err = normCategory(*p.Category); err != nil {
			return Finding{}, nil, err
		}
	}
	if p.Status != nil {
		status = strings.ToLower(strings.TrimSpace(*p.Status))
		if !slices.Contains(Statuses, status) {
			return Finding{}, nil, invalidf("status must be one of %s", strings.Join(Statuses, ", "))
		}
	}
	var out Finding
	var skipped []Skip
	err = s.w.InTx(ctx, func(tx *journal.Tx) error {
		skipped = nil
		cur, err := s.lockRow(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		var set pgdb.Filter
		var fields []string
		mark := func(col string, v any) {
			set.Add(col+" = $%d", v)
			fields = append(fields, col)
		}
		text := func(col string, v *string, curVal string) {
			if v != nil {
				if nv := strings.TrimSpace(*v); nv != curVal {
					mark(col, nv)
				}
			}
		}
		text("title", p.Title, cur.Title)
		if p.Severity != nil && sev != cur.Severity {
			mark("severity", sev)
		}
		if p.Category != nil && cat != cur.Category {
			mark("category", cat)
		}
		text("summary", p.Summary, cur.Summary)
		text("body_md", p.BodyMD, cur.BodyMD)
		text("boundaries", p.Boundaries, cur.Boundaries)
		text("derivation_reason", p.DerivationReason, cur.DerivationReason)
		if p.ExpkitRuleID != nil {
			if rid := strings.TrimSpace(*p.ExpkitRuleID); rid != cur.ExpkitRuleID {
				if err := s.checkRule(rid); err != nil {
					return err
				}
				mark("expkit_rule_id", rid)
			}
		}
		text("remark", p.Remark, cur.Remark)
		if p.AssetRefs != nil {
			assets, hosts, sk, err := s.resolveRefs(ctx, tx, actor, cur.OrganizationID, *p.AssetRefs)
			if err != nil {
				return err
			}
			skipped = sk
			if !sameSet(assets, cur.AssetIDs) {
				mark("asset_ids", assets)
			}
			if !sameSet(hosts, cur.HostIDs) {
				mark("host_ids", hosts)
			}
		}
		statusChanged := p.Status != nil && status != cur.Status
		if statusChanged {
			if err := checkTransition(cur.Status, status, actor); err != nil {
				return err
			}
			set.Add("status = $%d", status)
		}
		if len(set.Conds) == 0 {
			out = cur
			return nil
		}
		if out, err = scanFinding(tx.QueryRowContext(ctx, fmt.Sprintf(`UPDATE findings SET %s WHERE id = $%d RETURNING %s`,
			strings.Join(set.Conds, ", "), len(set.Args)+1, selectCols), append(set.Args, id)...).Scan); err != nil {
			return err
		}
		e := journal.Entry{OrganizationID: cur.OrganizationID, Kind: journal.KindFinding, EntityID: journal.ID(id), Actor: actor}
		if statusChanged {
			e.Op = journal.OpStatusChanged
			e.Detail = map[string]any{"from": cur.Status, "to": status}
			if len(fields) > 0 {
				e.Detail["fields"] = fields
			}
			if p.Remark != nil {
				if r := []rune(strings.TrimSpace(*p.Remark)); len(r) > 0 {
					e.Detail["remark"] = string(r[:min(len(r), maxRemarkDetail)])
				}
			}
		} else {
			e.Op, e.Detail = journal.OpUpdated, map[string]any{"fields": fields}
		}
		tx.Record(e)
		return nil
	})
	if err != nil {
		return Finding{}, nil, err
	}
	return out, skipped, nil
}

// Delete 软删漏洞并在流水中附带删除前状态。
func (s *Service) Delete(ctx context.Context, actor journal.Actor, scope, id int64) error {
	return s.w.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.lockRow(ctx, tx, scope, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET deleted_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		tx.Record(journal.Entry{OrganizationID: cur.OrganizationID, Kind: journal.KindFinding, EntityID: journal.ID(id), Op: journal.OpDeleted,
			Actor: actor, Detail: map[string]any{"status": cur.Status}})
		return nil
	})
}

type refRow struct {
	id, org int64
	ids     []int64
}

func lockRefRows(ctx context.Context, tx *journal.Tx, col string, ids []int64) ([]refRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, organization_id, `+col+` FROM findings
		WHERE deleted_at IS NULL AND `+col+` && $1::bigint[] ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []refRow
	for rows.Next() {
		var r refRow
		if err := rows.Scan(&r.id, &r.org, pgtype.NewMap().SQLScanner(&r.ids)); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func rewrite(ids []int64, mapping map[int64]int64) ([]int64, []int64) {
	out, hit := []int64{}, []int64(nil)
	for _, id := range ids {
		to, ok := mapping[id]
		if ok {
			hit = append(hit, id)
			id = to
		}
		if id > 0 && !slices.Contains(out, id) {
			out = append(out, id)
		}
	}
	return out, hit
}

// RewriteAssetRefsTx 在资产删除或归并事务内按 mapping 改写存活漏洞的 asset_ids（映射为 0 表示移除）。
func (s *Service) RewriteAssetRefsTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, mapping map[int64]int64) error {
	if len(mapping) == 0 {
		return nil
	}
	rows, err := lockRefRows(ctx, tx, "asset_ids", slices.Sorted(maps.Keys(mapping)))
	if err != nil {
		return err
	}
	for _, r := range rows {
		next, hit := rewrite(r.ids, mapping)
		if slices.Equal(next, r.ids) {
			continue
		}
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET asset_ids = $2 WHERE id = $1`, r.id, next); err != nil {
			return err
		}
		detail := map[string]any{"fields": []string{"asset_ids"}}
		var deleted, merged []int64
		for _, id := range hit {
			if mapping[id] > 0 {
				merged = append(merged, id)
			} else {
				deleted = append(deleted, id)
			}
		}
		if len(deleted) > 0 {
			detail["asset_deleted"] = deleted
		}
		if len(merged) > 0 {
			detail["merged_from"] = merged
		}
		tx.Record(journal.Entry{OrganizationID: r.org, Kind: journal.KindFinding, EntityID: journal.ID(r.id), Op: journal.OpUpdated, Actor: actor, Detail: detail})
	}
	return nil
}

// RewriteHostRefsTx 在主机归并事务内将存活漏洞 host_ids 中的 from 替换为 to 并去重。
func (s *Service) RewriteHostRefsTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, from, to int64) error {
	if from <= 0 || to <= 0 || from == to {
		return nil
	}
	rows, err := lockRefRows(ctx, tx, "host_ids", []int64{from})
	if err != nil {
		return err
	}
	for _, r := range rows {
		next, _ := rewrite(r.ids, map[int64]int64{from: to})
		if _, err := tx.ExecContext(ctx, `UPDATE findings SET host_ids = $2 WHERE id = $1`, r.id, next); err != nil {
			return err
		}
		tx.Record(journal.Entry{OrganizationID: r.org, Kind: journal.KindFinding, EntityID: journal.ID(r.id), Op: journal.OpUpdated, Actor: actor,
			Detail: map[string]any{"fields": []string{"host_ids"}, "merged_from": from}})
	}
	return nil
}

const orgFindings = `organization_id = $1 AND deleted_at IS NULL`

func orgDeletionCounts(ctx context.Context, q interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}, orgID int64) (map[string]int64, error) {
	var n int64
	err := q.QueryRowContext(ctx, `SELECT count(*) FROM findings WHERE `+orgFindings, orgID).Scan(&n)
	return map[string]int64{"findings": n}, err
}

// OrganizationDeletingTx 统计将随组织外键级联删除的存活漏洞数。
func (s *Service) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, _ journal.Actor) (map[string]int64, error) {
	return orgDeletionCounts(ctx, tx, orgID)
}

func (s *Service) OrganizationDeletionPreview(ctx context.Context, orgID int64) (map[string]int64, map[string]any, error) {
	counts, err := orgDeletionCounts(ctx, s.store.db, orgID)
	return counts, nil, err
}

func scoped(scope int64, f Filter) Filter {
	if scope > 0 {
		f.OrganizationID = scope
	}
	return f
}

func (s *Service) List(ctx context.Context, scope int64, f Filter) (httpx.Page[Finding], error) {
	return s.store.List(ctx, scoped(scope, f))
}

func (s *Service) Get(ctx context.Context, scope, id int64) (Finding, error) {
	f, err := scanFinding(s.store.db.QueryRowContext(ctx, `SELECT `+selectCols+` FROM findings
		WHERE id = $1 AND deleted_at IS NULL AND ($2 = 0 OR organization_id = $2)`, id, scope).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Finding{}, ErrNotFound
	}
	return f, err
}

// Titles 批量读取漏洞标题（含已删除记录），供引用方显示名称。
func (s *Service) Titles(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT id, title FROM findings WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var title string
		if err := rows.Scan(&id, &title); err != nil {
			return nil, err
		}
		out[id] = title
	}
	return out, rows.Err()
}

func (s *Service) InOrg(ctx context.Context, org, id int64) (bool, error) {
	_, err := s.Get(ctx, org, id)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) Tallies(ctx context.Context, scope int64, f Filter) ([]Tally, error) {
	return s.store.Tallies(ctx, scoped(scope, f))
}

// HostTallies 按受影响资产所属主机与直接引用主机合并去重后分组统计漏洞数量（无关联主机计入空串）。
func (s *Service) HostTallies(ctx context.Context, scope int64, f Filter, assetHost, hostKey map[int64]string) ([]HostTally, error) {
	return s.store.hostTallies(ctx, scoped(scope, f), assetHost, hostKey)
}

func (s *Service) AssetIDs(ctx context.Context, scope int64, f Filter, open bool) ([]int64, error) {
	return s.store.AssetIDs(ctx, scoped(scope, f), open)
}

func (s *Service) HostIDs(ctx context.Context, scope int64, f Filter, open bool) ([]int64, error) {
	w, err := scoped(scope, f).where()
	if err != nil {
		return nil, err
	}
	if open {
		w.Add("status = ANY($%d)", OpenStatuses)
	}
	rows, err := s.store.db.QueryContext(ctx, `SELECT DISTINCT unnest(host_ids) FROM findings WHERE `+strings.Join(w.Conds, " AND "), w.Args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func (s *Service) Counts(ctx context.Context) (Counts, error) { return s.store.Counts(ctx) }

func (s *Service) GraphLinks(ctx context.Context, edge string, q pgdb.LinkQuery) (pgdb.Links, error) {
	return s.store.GraphLinks(ctx, edge, q)
}

func (s *Service) GraphNodes(ctx context.Context, ids []int64) ([]pgdb.GraphNode, error) {
	return s.store.GraphNodes(ctx, ids)
}
