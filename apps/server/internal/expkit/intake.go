package expkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	IntakeStatusPending   = "pending"
	IntakeStatusAuthoring = "authoring"
	IntakeStatusInstalled = "installed"
	IntakeStatusRejected  = "rejected"
)

var (
	ruleIDRE            = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
	reservedIDs         = []string{"list", "info", "help"}
	validIntakeStatuses = []string{IntakeStatusPending, IntakeStatusAuthoring, IntakeStatusInstalled, IntakeStatusRejected}
)

// ValidateRuleID 按 profile.schema.json 约束校验规则 ID.
func ValidateRuleID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 64 || !ruleIDRE.MatchString(id) || slices.Contains(reservedIDs, id) {
		return fmt.Errorf("%w: rule id %q must be lowercase alphanumeric hyphen-separated (1..64 chars, excluding list/info/help)", ErrInvalid, id)
	}
	return nil
}

// Intake 表示一条 Expkit 规则录入; review_note 为审批说明, decision_note 为终审驳回或安装说明.
type Intake struct {
	ID                   int64     `json:"id"`
	ExpkitRuleID         string    `json:"expkit_rule_id"`
	Title                string    `json:"title"`
	Rationale            string    `json:"rationale"`
	Vulnerability        string    `json:"vulnerability"`
	FingerprintHint      string    `json:"fingerprint_hint"`
	ReproductionMD       string    `json:"reproduction_md"`
	TargetHint           string    `json:"target_hint"`
	SourceOrganizationID int64     `json:"source_organization_id"`
	SourceSessionID      int64     `json:"source_session_id"`
	SourceFindingID      int64     `json:"source_finding_id"`
	SourceAssetIDs       []int64   `json:"source_asset_ids"`
	Status               string    `json:"status"`
	FormSessionID        int64     `json:"form_session_id"`
	ReviewNote           string    `json:"review_note"`
	InstalledSHA256      string    `json:"installed_sha256"`
	DecisionNote         string    `json:"decision_note"`
	CreatedAt            time.Time `json:"created_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

type CreateIntakeInput struct {
	ExpkitRuleID         string  `json:"expkit_rule_id"`
	Title                string  `json:"title"`
	Rationale            string  `json:"rationale"`
	Vulnerability        string  `json:"vulnerability"`
	FingerprintHint      string  `json:"fingerprint_hint"`
	ReproductionMD       string  `json:"reproduction_md"`
	TargetHint           string  `json:"target_hint"`
	SourceOrganizationID int64   `json:"source_organization_id"`
	SourceSessionID      int64   `json:"-"`
	SourceFindingID      int64   `json:"source_finding_id"`
	SourceAssetIDs       []int64 `json:"source_asset_ids"`
}

type intakeStore struct {
	db *sql.DB
}

func newIntakeStore(db *sql.DB) *intakeStore {
	return &intakeStore{db: db}
}

const intakeCols = `
	id, expkit_rule_id, title, rationale, vulnerability, fingerprint_hint,
	reproduction_md, target_hint, source_organization_id, source_session_id, source_finding_id,
	source_asset_ids, status, form_session_id, review_note, installed_sha256, decision_note,
	created_at, updated_at
`

func scanIntake(scan func(...any) error) (Intake, error) {
	var r Intake
	err := scan(
		&r.ID, &r.ExpkitRuleID, &r.Title, &r.Rationale, &r.Vulnerability, &r.FingerprintHint,
		&r.ReproductionMD, &r.TargetHint, &r.SourceOrganizationID, &r.SourceSessionID, &r.SourceFindingID,
		pgtype.NewMap().SQLScanner(&r.SourceAssetIDs), &r.Status, &r.FormSessionID, &r.ReviewNote, &r.InstalledSHA256, &r.DecisionNote,
		&r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return Intake{}, err
	}
	if r.SourceAssetIDs == nil {
		r.SourceAssetIDs = []int64{}
	}
	return r, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func insertIntake(ctx context.Context, q rowQuerier, in CreateIntakeInput) (Intake, error) {
	return scanIntake(q.QueryRowContext(ctx, `
		INSERT INTO expkit_intakes (
			expkit_rule_id, title, rationale, vulnerability, fingerprint_hint,
			reproduction_md, target_hint, source_organization_id, source_session_id, source_finding_id,
			source_asset_ids, status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+intakeCols,
		in.ExpkitRuleID, in.Title, in.Rationale, in.Vulnerability, in.FingerprintHint, in.ReproductionMD, in.TargetHint,
		in.SourceOrganizationID, in.SourceSessionID, in.SourceFindingID, in.SourceAssetIDs, IntakeStatusPending,
	).Scan)
}

func (s *intakeStore) OpenCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM expkit_intakes WHERE status IN ($1, $2)`, IntakeStatusPending, IntakeStatusAuthoring).Scan(&n)
	return n, err
}

func (s *intakeStore) Get(ctx context.Context, id int64) (Intake, error) {
	r, err := scanIntake(s.db.QueryRowContext(ctx, `SELECT `+intakeCols+` FROM expkit_intakes WHERE id = $1`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Intake{}, fmt.Errorf("%w: intake %d", ErrNotFound, id)
	}
	return r, err
}

// IntakeFilter 是录入台账的检索条件: Status 为逗号分隔的状态 (空或 all 不限), Query 按关键词检索 (任一词命中, 命中词多的在前).
type IntakeFilter struct {
	Status string
	Query  string
	Limit  int
	Offset int
}

// intakeSearch 是录入的关键词条件, 列表与各状态计数共用.
func intakeSearch(query string) pgdb.Filter {
	var w pgdb.Filter
	w.Keywords(`(expkit_rule_id ILIKE $%[1]d OR title ILIKE $%[1]d OR vulnerability ILIKE $%[1]d OR rationale ILIKE $%[1]d OR fingerprint_hint ILIKE $%[1]d OR ('#' || id) ILIKE $%[1]d)`, query)
	return w
}

// List 按状态与关键词分页列出录入 (默认 50 条, 上限 200); Total 为筛选后的总数.
func (s *intakeStore) List(ctx context.Context, f IntakeFilter) (httpx.Page[Intake], error) {
	set, bad := pgdb.StatusSet(f.Status, validIntakeStatuses)
	if bad != "" {
		return httpx.Page[Intake]{}, fmt.Errorf("%w: unsupported intake status %q", ErrInvalid, bad)
	}
	w := intakeSearch(f.Query)
	if set != nil {
		w.Add("status = ANY($%d)", set)
	}
	return pgdb.List(ctx, s.db, intakeCols, "expkit_intakes", w,
		"CASE status WHEN 'authoring' THEN 0 WHEN 'pending' THEN 1 WHEN 'installed' THEN 2 ELSE 3 END, updated_at DESC, id DESC",
		f.Limit, f.Offset, scanIntake)
}

// Counts 统计关键词命中的录入在各状态下的数量 (不受状态筛选影响), 无记录的状态为 0.
func (s *intakeStore) Counts(ctx context.Context, query string) (map[string]int, error) {
	counts, err := pgdb.CountBy(ctx, s.db, "expkit_intakes", "status", intakeSearch(query))
	if err != nil {
		return nil, err
	}
	for _, st := range validIntakeStatuses {
		if _, ok := counts[st]; !ok {
			counts[st] = 0
		}
	}
	return counts, nil
}

func formatAuthorInput(intake Intake, reviewNote string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Author a generalized, reusable Expkit v2 rule for approved intake #%d.\n\n", intake.ID)
	fmt.Fprintf(&b, "- Requested expkit_rule_id: %s\n", intake.ExpkitRuleID)
	fmt.Fprintf(&b, "- Title: %s\n", intake.Title)
	fmt.Fprintf(&b, "- Working directory: intake-%d/ (keep all scratch files inside this subdirectory)\n", intake.ID)
	if intake.Vulnerability != "" {
		fmt.Fprintf(&b, "\n## Vulnerability Mechanism\n%s\n", intake.Vulnerability)
	}
	if intake.Rationale != "" {
		fmt.Fprintf(&b, "\n## Rationale & Coverage Gap\n%s\n", intake.Rationale)
	}
	if intake.FingerprintHint != "" {
		fmt.Fprintf(&b, "\n## Fingerprint Hint\n%s\n", intake.FingerprintHint)
	}
	if intake.ReproductionMD != "" {
		fmt.Fprintf(&b, "\n## Sanitized Reproduction Notes\n%s\n", intake.ReproductionMD)
	}
	if intake.TargetHint != "" {
		fmt.Fprintf(&b, "\n## Approved Validation Target Hint\n%s\n", intake.TargetHint)
	}
	if note := strings.TrimSpace(reviewNote); note != "" {
		fmt.Fprintf(&b, "\n## Reviewer Instructions\n%s\n", note)
	}
	b.WriteString("\nDeliver the completed, validated rule snapshot via FormAdd and finish with FormDone.")
	return b.String()
}
