package asset

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const (
	FingerprintIntakeStatusPending   = "pending"
	FingerprintIntakeStatusAuthoring = "authoring"
	FingerprintIntakeStatusInstalled = "installed"
	FingerprintIntakeStatusRejected  = "rejected"
)

var (
	validFingerprintIntakeStatuses = []string{
		FingerprintIntakeStatusPending,
		FingerprintIntakeStatusAuthoring,
		FingerprintIntakeStatusInstalled,
		FingerprintIntakeStatusRejected,
	}
	fpOrgScopedRE = regexp.MustCompile(`(?i)\b(?:asset\.organization_id|asset\.network_id|host\.ip|host\.hostname)\b`)
	fpSpecificRE  = regexp.MustCompile(`(?i)\b(?:http\.header|http\.body\.|http\.icon\.|service\.banner|service\.app|cert\.|tls\.)`)
	fpSecretRE    = regexp.MustCompile(`(?i)(?:-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|AKIA[0-9A-Z]{16}|ghp_[A-Za-z0-9]{20,}|eyJ[A-Za-z0-9_-]{10,}\.eyJ[A-Za-z0-9_-]{10,}\.|authorization\s*:\s*bearer\s+[A-Za-z0-9._-]{16,})`)
)

var FingerprintCategories = []string{
	"protocol", "service", "server", "database", "network",
	"middleware", "framework", "cms", "devops", "app", "other",
}

// FingerprintIntake 表示一条指纹规则录入; ReviewNote 为审批说明, DecisionNote 为终审说明, InstalledSHA256 绑定安装快照.
type FingerprintIntake struct {
	ID                     int64     `json:"id"`
	FingerprintKey         string    `json:"fingerprint_key"`
	Name                   string    `json:"name"`
	Category               string    `json:"category"`
	Rationale              string    `json:"rationale"`
	EvidenceMD             string    `json:"evidence_md"`
	DSLHint                string    `json:"dsl_hint"`
	SourceOrganizationID   int64     `json:"source_organization_id"`
	SourceSessionID        int64     `json:"source_session_id"`
	SourceAssetIDs         []int64   `json:"source_asset_ids"`
	Status                 string    `json:"status"`
	FormSessionID          int64     `json:"form_session_id"`
	ReviewNote             string    `json:"review_note"`
	InstalledFingerprintID int64     `json:"installed_fingerprint_id"`
	DecisionNote           string    `json:"decision_note,omitempty"`
	InstalledSHA256        string    `json:"installed_sha256,omitempty"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

type UpsertFingerprintIntakeInput struct {
	Name                 string  `json:"name"`
	Category             string  `json:"category"`
	Rationale            string  `json:"rationale"`
	EvidenceMD           string  `json:"evidence_md"`
	DSLHint              string  `json:"dsl_hint"`
	SourceOrganizationID int64   `json:"source_organization_id"`
	SourceAssetIDs       []int64 `json:"source_asset_ids"`
}

type FingerprintDraft struct {
	Name        string `json:"name" jsonschema:"Unique human-readable fingerprint technology tag name (1-64 chars, e.g. Apache Tomcat)"`
	Category    string `json:"category" jsonschema:"Component category: protocol, service, server, database, network, middleware, framework, cms, devops, app, or other"`
	RuleDSL     string `json:"rule_dsl" jsonschema:"Ocellus boolean asset DSL expression matching this component"`
	Description string `json:"description,omitempty" jsonschema:"Concise technical rationale explaining what signals this fingerprint matches"`
	Enabled     *bool  `json:"enabled,omitempty" jsonschema:"Whether the rule is active upon installation (defaults to true)"`
	Notes       string `json:"notes,omitempty" jsonschema:"Author verification notes: signal selection, false-positive analysis, and edge cases checked"`
}

type FingerprintDraftWarning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type FingerprintDraftValidation struct {
	Valid         bool                      `json:"valid"`
	Normalized    Fingerprint               `json:"normalized"`
	Existing      *Fingerprint              `json:"existing,omitempty"`
	Warnings      []FingerprintDraftWarning `json:"warnings,omitempty"`
	MatchedAssets *int                      `json:"matched_assets,omitempty"`
	SampleAssets  []Asset                   `json:"sample_assets,omitempty"`
}

type FingerprintInstallResult struct {
	Fingerprint Fingerprint        `json:"fingerprint"`
	Overrode    bool               `json:"overrode"`
	Intake      *FingerprintIntake `json:"intake,omitempty"`
}

const fpIntakeCols = `
	id, fingerprint_key, name, category, rationale, evidence_md, dsl_hint,
	source_organization_id, source_session_id, source_asset_ids, status,
	form_session_id, review_note, installed_fingerprint_id, decision_note, installed_sha256,
	created_at, updated_at
`

func scanFingerprintIntake(scan func(...any) error) (FingerprintIntake, error) {
	var r FingerprintIntake
	err := scan(
		&r.ID, &r.FingerprintKey, &r.Name, &r.Category, &r.Rationale, &r.EvidenceMD, &r.DSLHint,
		&r.SourceOrganizationID, &r.SourceSessionID, pgtype.NewMap().SQLScanner(&r.SourceAssetIDs), &r.Status,
		&r.FormSessionID, &r.ReviewNote, &r.InstalledFingerprintID, &r.DecisionNote, &r.InstalledSHA256,
		&r.CreatedAt, &r.UpdatedAt,
	)
	if err != nil {
		return FingerprintIntake{}, err
	}
	if r.SourceAssetIDs == nil {
		r.SourceAssetIDs = []int64{}
	}
	return r, nil
}

func NormalizeFingerprintKey(name string) string {
	k := slugFingerprintKey(name)
	if k == "" && strings.TrimSpace(name) != "" {
		k = fmt.Sprintf("rule-%x", strings.ToLower(strings.TrimSpace(name)))
		if len(k) > 64 {
			k = k[:64]
		}
	}
	return k
}

// FindFingerprintConflict 查找同 key 或同 name (不区分大小写) 的已有指纹规则.
func (s *store) FindFingerprintConflict(ctx context.Context, key, name string) (*Fingerprint, error) {
	key = strings.TrimSpace(key)
	name = strings.TrimSpace(name)
	if key == "" && name == "" {
		return nil, nil
	}
	fp, err := scanFingerprint(s.db.QueryRowContext(ctx, `
		SELECT `+fingerprintCols+`
		FROM fingerprints
		WHERE key = $1 OR LOWER(name) = LOWER($2)
		ORDER BY id
		LIMIT 1`, key, name).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &fp, nil
}

type intakeFields struct {
	key, name, category, rationale string
	assetIDs                       []int64
}

func normalizeIntake(in UpsertFingerprintIntakeInput) (intakeFields, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return intakeFields{}, invalidf("fingerprint name is required")
	}
	if utf8.RuneCountInString(name) > 64 {
		return intakeFields{}, invalidf("fingerprint name must be at most 64 characters")
	}
	cat := strings.ToLower(strings.TrimSpace(in.Category))
	if cat == "" {
		cat = "service"
	}
	if !rule.ValidCategory(cat) {
		return intakeFields{}, invalidf("category %q is not supported", cat)
	}
	rationale := strings.TrimSpace(in.Rationale)
	if rationale == "" {
		return intakeFields{}, invalidf("rationale is required")
	}
	assetIDs := []int64{}
	for _, id := range in.SourceAssetIDs {
		if id > 0 && !slices.Contains(assetIDs, id) {
			assetIDs = append(assetIDs, id)
		}
	}
	return intakeFields{key: NormalizeFingerprintKey(name), name: name, category: cat, rationale: rationale, assetIDs: assetIDs}, nil
}

func (s *store) OpenFingerprintIntakeCount(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM fingerprint_intakes WHERE status IN ($1, $2)`, FingerprintIntakeStatusPending, FingerprintIntakeStatusAuthoring).Scan(&n)
	return n, err
}

// FingerprintIntakeFilter 是录入台账的检索条件: Status 为逗号分隔的状态 (空或 all 不限), Query 按关键词检索 (任一词命中, 命中词多的在前).
type FingerprintIntakeFilter struct {
	Status string
	Query  string
	Limit  int
	Offset int
}

// fingerprintIntakeSearch 是录入的关键词条件, 列表与各状态计数共用.
func fingerprintIntakeSearch(query string) pgdb.Filter {
	var w pgdb.Filter
	w.Keywords(`(name ILIKE $%[1]d OR fingerprint_key ILIKE $%[1]d OR category ILIKE $%[1]d OR rationale ILIKE $%[1]d OR dsl_hint ILIKE $%[1]d OR ('#' || id) ILIKE $%[1]d)`, query)
	return w
}

// ListFingerprintIntakes 按状态与关键词分页列出录入 (默认 50 条, 上限 200); Total 为筛选后的总数.
func (s *store) ListFingerprintIntakes(ctx context.Context, f FingerprintIntakeFilter) (httpx.Page[FingerprintIntake], error) {
	set, bad := pgdb.StatusSet(f.Status, validFingerprintIntakeStatuses)
	if bad != "" {
		return httpx.Page[FingerprintIntake]{}, invalidf("unsupported intake status %q", bad)
	}
	w := fingerprintIntakeSearch(f.Query)
	if set != nil {
		w.Add("status = ANY($%d)", set)
	}
	return pgdb.List(ctx, s.db, fpIntakeCols, "fingerprint_intakes", w,
		"CASE status WHEN 'authoring' THEN 0 WHEN 'pending' THEN 1 WHEN 'installed' THEN 2 ELSE 3 END, updated_at DESC, id DESC",
		f.Limit, f.Offset, scanFingerprintIntake)
}

// FingerprintIntakeCounts 统计关键词命中的录入在各状态下的数量 (不受状态筛选影响), 无记录的状态为 0.
func (s *store) FingerprintIntakeCounts(ctx context.Context, query string) (map[string]int, error) {
	counts, err := pgdb.CountBy(ctx, s.db, "fingerprint_intakes", "status", fingerprintIntakeSearch(query))
	if err != nil {
		return nil, err
	}
	for _, st := range validFingerprintIntakeStatuses {
		if _, ok := counts[st]; !ok {
			counts[st] = 0
		}
	}
	return counts, nil
}

// ValidateFingerprintDraft 校验草稿语法, 冲突与静态告警; includeSamples 为假时跳过实库命中预览以防隔离工作空间跨租户泄露.
func (s *store) ValidateFingerprintDraft(ctx context.Context, draft FingerprintDraft, includeSamples bool) (FingerprintDraftValidation, error) {
	enabled := true
	if draft.Enabled != nil {
		enabled = *draft.Enabled
	}
	fp := Fingerprint{
		Name:        draft.Name,
		Category:    draft.Category,
		RuleDSL:     draft.RuleDSL,
		Description: draft.Description,
		Enabled:     enabled,
	}
	if err := normalizeFingerprint(&fp); err != nil {
		return FingerprintDraftValidation{}, err
	}
	set := rule.CompileSet([]rule.Rule{{Key: fp.Key, Name: fp.Name, Category: fp.Category, DSL: fp.RuleDSL}})
	if set == nil {
		return FingerprintDraftValidation{}, invalidf("rule_dsl could not be compiled")
	}

	var warnings []FingerprintDraftWarning
	if fpOrgScopedRE.MatchString(fp.RuleDSL) {
		warnings = append(warnings, FingerprintDraftWarning{
			Code:    "org_scoped_clause",
			Message: "rule_dsl references host.ip, host.hostname, asset.organization_id or asset.network_id; generalized fingerprints should match reusable protocol/HTTP/TLS/certificate signals instead",
		})
	}
	if !fpSpecificRE.MatchString(fp.RuleDSL) {
		warnings = append(warnings, FingerprintDraftWarning{
			Code:    "broad_rule",
			Message: "rule_dsl does not include any header, body, title, icon, banner, fingerprint or certificate discriminator and may cause broad false positives",
		})
	}
	if fpSecretRE.MatchString(fp.RuleDSL) || fpSecretRE.MatchString(fp.Description) || fpSecretRE.MatchString(draft.Notes) {
		warnings = append(warnings, FingerprintDraftWarning{
			Code:    "possible_secret",
			Message: "possible secret token or private key material detected in rule draft",
		})
	}

	existing, err := s.FindFingerprintConflict(ctx, fp.Key, fp.Name)
	if err != nil {
		return FingerprintDraftValidation{}, err
	}
	if existing != nil {
		warnings = append(warnings, FingerprintDraftWarning{
			Code:    "override_existing",
			Message: fmt.Sprintf("fingerprint %q (key %q) already exists; human reviewer must explicitly allow overwriting or rename it", existing.Name, existing.Key),
		})
	}

	val := FingerprintDraftValidation{
		Valid:      true,
		Normalized: fp,
		Existing:   existing,
		Warnings:   warnings,
	}
	if includeSamples {
		if page, serr := s.SearchAssets(ctx, AssetFilter{Query: fp.RuleDSL, Limit: 5}); serr == nil {
			n := page.Total
			val.MatchedAssets = &n
			val.SampleAssets = page.Items
		}
	}
	return val, nil
}

func FormatFingerprintAuthorInput(intake FingerprintIntake, reviewerNote string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Author a generalized Ocellus boolean DSL fingerprint rule for approved fingerprint intake #%d.\n\n", intake.ID)
	fmt.Fprintf(&b, "- Requested name: `%s`\n", intake.Name)
	fmt.Fprintf(&b, "- Normalized key: `%s`\n", intake.FingerprintKey)
	fmt.Fprintf(&b, "- Requested category: `%s`\n", intake.Category)
	if intake.DSLHint != "" {
		fmt.Fprintf(&b, "- DSL hint: `%s`\n", intake.DSLHint)
	}
	if strings.TrimSpace(reviewerNote) != "" {
		fmt.Fprintf(&b, "\n## Reviewer instructions (follow strictly)\n%s\n", strings.TrimSpace(reviewerNote))
	}
	fmt.Fprintf(&b, "\n## Rationale\n%s\n", intake.Rationale)
	if intake.EvidenceMD != "" {
		fmt.Fprintf(&b, "\n## Sanitized observation evidence\n%s\n", intake.EvidenceMD)
	}
	fmt.Fprintf(&b, "\nValidate your draft with `ocellus__fingerprint_validate`, then submit the final immutable snapshot via `FormAdd` and finish with `FormDone`.\n")
	return b.String()
}
