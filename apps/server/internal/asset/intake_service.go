package asset

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

const FingerprintAuthorRole = "ocellus:fingerprint-author"

// UnavailableError 表示依赖能力暂时不可用 (HTTP 503).
type UnavailableError struct {
	Msg, Key string
	Intake   *FingerprintIntake
}

func (e UnavailableError) Error() string { return e.Msg }

func (UnavailableError) HTTPStatus() int { return http.StatusServiceUnavailable }

func (e UnavailableError) ErrorKey() (string, map[string]any) { return e.Key, nil }

// FingerprintDraftSHA256 计算指纹草稿规范化 JSON 的 SHA-256 摘要.
func FingerprintDraftSHA256(d FingerprintDraft) string {
	raw, _ := json.Marshal(d)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// FingerprintSnapshot 为终审快照; SHA256 对应最新一份草稿, 供安装阶段校验.
type FingerprintSnapshot struct {
	SHA256 string                    `json:"sha256"`
	Items  []FingerprintSnapshotItem `json:"items"`
}

type FingerprintSnapshotItem struct {
	Draft      FingerprintDraft            `json:"draft"`
	Validation *FingerprintDraftValidation `json:"validation,omitempty"`
	Error      string                      `json:"error,omitempty"`
}

type FingerprintInstall struct {
	SHA256        string `json:"sha256"`
	AllowOverride bool   `json:"allow_override"`
	Note          string `json:"note,omitempty"`
}

type FingerprintIntakeList struct {
	Items  []FingerprintIntake `json:"items"`
	Total  int                 `json:"total"`
	Counts map[string]int      `json:"counts"`
}

func intakeEntry(id int64, op journal.Op, by journal.Actor, detail map[string]any) journal.Entry {
	return entry(0, journal.KindFingerprintIntake, id, op, by, detail)
}

func intakeByIDTx(ctx context.Context, q dbtx, id int64, lock bool) (FingerprintIntake, error) {
	query := `SELECT ` + fpIntakeCols + ` FROM fingerprint_intakes WHERE id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	r, err := scanFingerprintIntake(q.QueryRowContext(ctx, query, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return FingerprintIntake{}, NotFoundError{Msg: fmt.Sprintf("fingerprint intake %d not found", id), Key: "intake.notFound", Args: map[string]any{"id": id}}
	}
	return r, err
}

func intakeFinalized(r FingerprintIntake) error {
	return ConflictError{Msg: fmt.Sprintf("fingerprint intake %d is already %s", r.ID, r.Status), Key: "intake.finalized", Args: map[string]any{"status": r.Status}}
}

// CreateFingerprintIntake 提交待审批指纹录入; 同会话同组件重复提交返回现有 pending 录入 (created=false).
func (s *Service) CreateFingerprintIntake(ctx context.Context, by journal.Actor, in CreateFingerprintIntakeInput) (FingerprintIntake, bool, error) {
	f, err := normalizeIntake(in)
	if err != nil {
		return FingerprintIntake{}, false, err
	}
	org := max(in.SourceOrganizationID, 0)
	if org == organization.AuthorWorkspaceID {
		return FingerprintIntake{}, false, invalidf("cannot submit an intake from the rule authoring workspace")
	}
	if org > 0 {
		ok, err := s.ports.Organizations.Exists(ctx, org)
		if err != nil {
			return FingerprintIntake{}, false, err
		}
		if !ok {
			return FingerprintIntake{}, false, organizationNotFound(org)
		}
	}
	session := by.SessionID()
	var out FingerprintIntake
	var created bool
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		if len(f.assetIDs) > 0 {
			var found []int64
			rows, err := tx.QueryContext(ctx, `
				SELECT a.id FROM assets a
				WHERE a.id = ANY($1) AND ($2 = 0 OR EXISTS (SELECT 1 FROM organization_hosts oh WHERE oh.organization_id = $2 AND oh.host_id = a.host_id))`,
				f.assetIDs, org)
			if err != nil {
				return err
			}
			for rows.Next() {
				var id int64
				if err := rows.Scan(&id); err != nil {
					rows.Close()
					return err
				}
				found = append(found, id)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			for _, id := range f.assetIDs {
				if !slices.Contains(found, id) {
					return InvalidError{Msg: fmt.Sprintf("asset %d is not an asset of the source organization", id), Key: "intake.assetNotFound", Args: map[string]any{"id": id}}
				}
			}
		}
		if session > 0 {
			if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, fmt.Sprintf("fingerprint_intake:%d:%s", session, f.key)); err != nil {
				return err
			}
			r, err := scanFingerprintIntake(tx.QueryRowContext(ctx, `
				SELECT `+fpIntakeCols+` FROM fingerprint_intakes
				WHERE source_session_id = $1 AND fingerprint_key = $2 AND status = 'pending' ORDER BY id LIMIT 1`, session, f.key).Scan)
			if err == nil {
				out = r
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		r, err := scanFingerprintIntake(tx.QueryRowContext(ctx, `
			INSERT INTO fingerprint_intakes (
				fingerprint_key, name, category, rationale, evidence_md, dsl_hint,
				source_organization_id, source_session_id, source_asset_ids, status
			)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 'pending')
			RETURNING `+fpIntakeCols,
			f.key, f.name, f.category, f.rationale, strings.TrimSpace(in.EvidenceMD), strings.TrimSpace(in.DSLHint), org, session, f.assetIDs).Scan)
		if err != nil {
			return err
		}
		out, created = r, true
		tx.Record(intakeEntry(r.ID, journal.OpCreated, by, map[string]any{
			"source_organization_id": org, "source_session_id": session, "fingerprint_key": f.key,
		}))
		return nil
	})
	return out, created, err
}

func (s *Service) retireForm(ctx context.Context, sessionID int64) {
	if sessionID <= 0 || s.ports.Forms == nil {
		return
	}
	if err := s.ports.Forms.StopSession(ctx, sessionID); err != nil {
		slog.Warn("stop a fingerprint intake form session failed", "session_id", sessionID, "err", err)
	}
	if err := s.ports.Forms.ArchiveSession(ctx, sessionID); err != nil {
		slog.Warn("archive a fingerprint intake form session failed", "session_id", sessionID, "err", err)
	}
}

// ApproveFingerprintIntake 将待审批录入推进至 authoring 并创建编写表单; 对 authoring 再次调用会停用归档原会话并重开, 同键并发 authoring 返回 409.
func (s *Service) ApproveFingerprintIntake(ctx context.Context, by journal.Actor, id int64, note string) (FingerprintIntake, error) {
	if s.ports.Forms == nil {
		return FingerprintIntake{}, UnavailableError{Msg: "fingerprint rule authoring is unavailable", Key: "intake.formsUnavailable"}
	}
	defer s.lockIntake(id)()
	note = strings.TrimSpace(note)
	var cur FingerprintIntake
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		if cur, err = intakeByIDTx(ctx, tx, id, true); err != nil {
			return err
		}
		switch cur.Status {
		case FingerprintIntakeStatusAuthoring:
			return nil
		case FingerprintIntakeStatusPending:
		default:
			return intakeFinalized(cur)
		}
		cur, err = scanFingerprintIntake(tx.QueryRowContext(ctx, `
			UPDATE fingerprint_intakes
			SET status = 'authoring', review_note = $2
			WHERE id = $1
			RETURNING `+fpIntakeCols, id, note).Scan)
		if pgdb.IsUniqueViolation(err) {
			return ConflictError{Msg: fmt.Sprintf("fingerprint %q already has an intake in authoring", cur.Name), Key: "intake.authoringTaken", Args: map[string]any{"name": cur.Name}}
		}
		if err != nil {
			return err
		}
		tx.Record(intakeEntry(id, journal.OpApproved, by, map[string]any{"note": note}))
		return nil
	})
	if err != nil {
		return FingerprintIntake{}, err
	}
	s.retireForm(ctx, cur.FormSessionID)
	sessionID, err := s.ports.Forms.StartForm(ctx, organization.AuthorWorkspaceID, FingerprintAuthorRole, FormatFingerprintAuthorInput(cur, cmpOr(note, cur.ReviewNote)))
	if err != nil {
		// 启动失败时清零 form_session_id 并保留 authoring 状态以支持重试.
		_ = s.setFormSession(context.WithoutCancel(ctx), by, id, cur.FormSessionID, 0)
		cur.FormSessionID = 0
		return FingerprintIntake{}, UnavailableError{Msg: "start the fingerprint author session: " + err.Error(), Key: "intake.formStartFailed", Intake: &cur}
	}
	if err := s.setFormSession(ctx, by, id, cur.FormSessionID, sessionID); err != nil {
		s.retireForm(context.WithoutCancel(ctx), sessionID)
		return FingerprintIntake{}, err
	}
	return intakeByIDTx(ctx, s.store.db, id, false)
}

func (s *Service) setFormSession(ctx context.Context, by journal.Actor, id, from, to int64) error {
	return s.journal.InTx(ctx, func(tx *journal.Tx) error {
		res, err := tx.ExecContext(ctx, `UPDATE fingerprint_intakes SET form_session_id = $3 WHERE id = $1 AND status = 'authoring' AND form_session_id = $2 AND $2 <> $3`, id, from, to)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			tx.Record(intakeEntry(id, journal.OpUpdated, by, map[string]any{"form_session_id": to}))
		}
		return nil
	})
}

// RejectFingerprintIntake 驳回 pending 或 authoring 录入, 关联表单会话由流水反应收起.
func (s *Service) RejectFingerprintIntake(ctx context.Context, by journal.Actor, id int64, note string) (FingerprintIntake, error) {
	defer s.lockIntake(id)()
	note = strings.TrimSpace(note)
	var out FingerprintIntake
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := intakeByIDTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if cur.Status != FingerprintIntakeStatusPending && cur.Status != FingerprintIntakeStatusAuthoring {
			return intakeFinalized(cur)
		}
		out, err = scanFingerprintIntake(tx.QueryRowContext(ctx, `
			UPDATE fingerprint_intakes
			SET status = 'rejected', decision_note = $2
			WHERE id = $1
			RETURNING `+fpIntakeCols, id, note).Scan)
		if err != nil {
			return err
		}
		tx.Record(intakeEntry(id, journal.OpRejected, by, map[string]any{"note": note, "stage": cur.Status}))
		return nil
	})
	return out, err
}

func (s *Service) fingerprintSnapshots(ctx context.Context, r FingerprintIntake) ([]FingerprintDraft, error) {
	if s.ports.Forms == nil {
		return nil, UnavailableError{Msg: "fingerprint rule authoring is unavailable", Key: "intake.formsUnavailable"}
	}
	if r.FormSessionID <= 0 {
		return nil, nil
	}
	items, err := s.ports.Forms.FormSnapshot(ctx, r.FormSessionID)
	if err != nil {
		return nil, err
	}
	out := make([]FingerprintDraft, 0, len(items))
	for _, raw := range items {
		var d FingerprintDraft
		if err := json.Unmarshal(raw, &d); err != nil {
			continue
		}
		out = append(out, d)
	}
	return out, nil
}

// FingerprintIntakeSnapshot 返回编写会话最新草稿及其含实库命中预览的校验结果; 无草稿返回 404.
func (s *Service) FingerprintIntakeSnapshot(ctx context.Context, id int64) (FingerprintSnapshot, error) {
	r, err := intakeByIDTx(ctx, s.store.db, id, false)
	if err != nil {
		return FingerprintSnapshot{}, err
	}
	drafts, err := s.fingerprintSnapshots(ctx, r)
	if err != nil {
		return FingerprintSnapshot{}, err
	}
	if len(drafts) == 0 {
		return FingerprintSnapshot{}, NotFoundError{Msg: fmt.Sprintf("fingerprint intake %d has no submitted draft", id), Key: "intake.noSnapshot"}
	}
	d := drafts[len(drafts)-1]
	item := FingerprintSnapshotItem{Draft: d}
	val, err := s.store.ValidateFingerprintDraft(ctx, d, true)
	var invalid InvalidError
	switch {
	case errors.As(err, &invalid):
		item.Error = err.Error()
	case err != nil:
		return FingerprintSnapshot{}, err
	default:
		item.Validation = &val
	}
	return FingerprintSnapshot{SHA256: FingerprintDraftSHA256(d), Items: []FingerprintSnapshotItem{item}}, nil
}

// InstallFingerprintIntake 按表单快照中匹配 in.SHA256 的草稿安装或覆盖指纹规则, 推进录入至 installed 并作废规则缓存.
func (s *Service) InstallFingerprintIntake(ctx context.Context, by journal.Actor, id int64, in FingerprintInstall) (FingerprintInstallResult, error) {
	defer s.lockIntake(id)()
	cur, err := intakeByIDTx(ctx, s.store.db, id, false)
	if err != nil {
		return FingerprintInstallResult{}, err
	}
	switch cur.Status {
	case FingerprintIntakeStatusAuthoring:
	case FingerprintIntakeStatusPending:
		return FingerprintInstallResult{}, ConflictError{Msg: fmt.Sprintf("fingerprint intake %d is not approved", id), Key: "intake.notApproved"}
	default:
		return FingerprintInstallResult{}, intakeFinalized(cur)
	}
	drafts, err := s.fingerprintSnapshots(ctx, cur)
	if err != nil {
		return FingerprintInstallResult{}, err
	}
	want := strings.ToLower(strings.TrimSpace(in.SHA256))
	idx := slices.IndexFunc(drafts, func(d FingerprintDraft) bool { return want != "" && FingerprintDraftSHA256(d) == want })
	if idx < 0 {
		return FingerprintInstallResult{}, ConflictError{Msg: fmt.Sprintf("fingerprint intake %d has no submitted draft with sha256 %q: review the current snapshot", id, in.SHA256), Key: "intake.snapshotChanged"}
	}
	draft := drafts[idx]
	val, err := s.store.ValidateFingerprintDraft(ctx, draft, false)
	if err != nil {
		return FingerprintInstallResult{}, err
	}
	fp := val.Normalized
	var out FingerprintInstallResult
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		r, err := intakeByIDTx(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if r.Status != FingerprintIntakeStatusAuthoring || r.FormSessionID != cur.FormSessionID {
			return ConflictError{Msg: fmt.Sprintf("fingerprint intake %d changed during the install", id), Key: "intake.snapshotChanged"}
		}
		var existingID int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM fingerprints WHERE key = $1 OR lower(name) = lower($2) ORDER BY id LIMIT 1`, fp.Key, fp.Name).Scan(&existingID)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if err := createFingerprintTx(ctx, tx, by, &fp); err != nil {
				return err
			}
		case err != nil:
			return err
		case !in.AllowOverride:
			return fingerprintExists(fp.Name)
		default:
			got, _, err := updateFingerprintTx(ctx, tx, by, existingID, FingerprintPatch{
				Name: &fp.Name, Category: &fp.Category, RuleDSL: &fp.RuleDSL, Description: &fp.Description, Enabled: &fp.Enabled,
			})
			if err != nil {
				return err
			}
			fp, out.Overrode = got, true
		}
		sum := FingerprintDraftSHA256(draft)
		installed, err := scanFingerprintIntake(tx.QueryRowContext(ctx, `
			UPDATE fingerprint_intakes
			SET status = 'installed', installed_fingerprint_id = $2, fingerprint_key = $3, name = $4, installed_sha256 = $5, decision_note = $6
			WHERE id = $1
			RETURNING `+fpIntakeCols, id, fp.ID, fp.Key, fp.Name, sum, strings.TrimSpace(in.Note)).Scan)
		if err != nil {
			return err
		}
		out.Intake = &installed
		tx.Record(intakeEntry(id, journal.OpInstalled, by, map[string]any{"fingerprint_id": fp.ID, "sha256": sum, "overrode": out.Overrode}))
		return nil
	})
	if err != nil {
		return FingerprintInstallResult{}, err
	}
	out.Fingerprint = fp
	s.store.invalidateRules()
	return out, nil
}

// CloseFingerprintIntakeForm 幂等停用并归档已驳回或已安装录入的表单会话, 由流水反应调用.
func (s *Service) CloseFingerprintIntakeForm(ctx context.Context, id int64) error {
	r, err := intakeByIDTx(ctx, s.store.db, id, false)
	if err != nil {
		var nf NotFoundError
		if errors.As(err, &nf) {
			return nil
		}
		return err
	}
	if r.FormSessionID <= 0 || (r.Status != FingerprintIntakeStatusRejected && r.Status != FingerprintIntakeStatusInstalled) || s.ports.Forms == nil {
		return nil
	}
	if err := s.ports.Forms.StopSession(ctx, r.FormSessionID); err != nil {
		return err
	}
	return s.ports.Forms.ArchiveSession(ctx, r.FormSessionID)
}

func (s *Service) GetFingerprintIntake(ctx context.Context, id int64) (FingerprintIntake, error) {
	return intakeByIDTx(ctx, s.store.db, id, false)
}

func (s *Service) ListFingerprintIntakes(ctx context.Context, status string, limit, offset int) (FingerprintIntakeList, error) {
	all, err := s.store.ListFingerprintIntakes(ctx, status)
	if err != nil {
		return FingerprintIntakeList{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	from := min(max(offset, 0), len(all.Items))
	to := min(from+limit, len(all.Items))
	return FingerprintIntakeList{Items: all.Items[from:to], Total: len(all.Items), Counts: all.Counts}, nil
}

func (s *Service) OpenFingerprintIntakeCount(ctx context.Context) (int64, error) {
	return s.store.OpenFingerprintIntakeCount(ctx)
}

func (s *Service) ValidateFingerprintDraft(ctx context.Context, d FingerprintDraft, includeSamples bool) (FingerprintDraftValidation, error) {
	return s.store.ValidateFingerprintDraft(ctx, d, includeSamples)
}
