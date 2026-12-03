package expkit

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/pgdb"
)

type InstallInput struct {
	SHA256        string `json:"sha256"`
	AllowOverride bool   `json:"allow_override"`
	Note          string `json:"note,omitempty"`
}

type IntakeInstall struct {
	InstallResult
	Intake Intake `json:"intake"`
}

// IntakeSnapshot 为终审快照; SHA256 对应最后一份草稿, 供安装阶段校验一致性.
type IntakeSnapshot struct {
	SHA256 string         `json:"sha256"`
	Items  []SnapshotItem `json:"items"`
}

type SnapshotItem struct {
	Draft      ExpkitDraft      `json:"draft"`
	Validation *DraftValidation `json:"validation,omitempty"`
	Error      string           `json:"error,omitempty"`
}

func intakeEntry(in Intake, op journal.Op, actor journal.Actor, detail map[string]any) journal.Entry {
	return journal.Entry{OrganizationID: in.SourceOrganizationID, Kind: journal.KindExpkitIntake, EntityID: journal.ID(in.ID), Op: op, Actor: actor, Detail: detail}
}

func withNote(detail map[string]any, note string) map[string]any {
	if note != "" {
		detail["note"] = note
	}
	return detail
}

func (s *Service) GetIntake(ctx context.Context, id int64) (Intake, error) {
	return s.intakes.Get(ctx, id)
}

func (s *Service) ListIntakes(ctx context.Context, status string, limit, offset int) (IntakePage, error) {
	all, err := s.intakes.List(ctx, status)
	if err != nil {
		return IntakePage{}, err
	}
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	from := min(max(offset, 0), len(all.Items))
	to := min(from+limit, len(all.Items))
	return IntakePage{Items: all.Items[from:to], Total: len(all.Items), Counts: all.Counts}, nil
}

func (s *Service) OpenIntakeCount(ctx context.Context) (int64, error) {
	return s.intakes.OpenCount(ctx)
}

// CreateIntake 创建待审批录入并记录 expkit_intake.created; 会话提交强制绑定所属组织与自身会话, 来源漏洞与资产须归属来源组织.
func (s *Service) CreateIntake(ctx context.Context, actor journal.Actor, orgID int64, in CreateIntakeInput) (Intake, error) {
	if actor.Kind == journal.ActorSession {
		if orgID <= 0 {
			return Intake{}, fmt.Errorf("%w: a session submits an intake from its organization", ErrInvalid)
		}
		in.SourceSessionID = actor.SessionID()
	} else if in.SourceSessionID != 0 {
		return Intake{}, fmt.Errorf("%w: source_session_id is set by the server", ErrInvalid)
	}
	if orgID > 0 {
		in.SourceOrganizationID = orgID
	}
	in, err := normalizeIntake(in)
	if err != nil {
		return Intake{}, err
	}
	src := in.SourceOrganizationID
	switch {
	case src == organization.AuthorWorkspaceID:
		return Intake{}, fmt.Errorf("%w: cannot submit an intake from the rule authoring workspace", ErrInvalid)
	case src > 0:
		ok, err := s.orgs.Exists(ctx, src)
		if err != nil {
			return Intake{}, err
		}
		if !ok {
			return Intake{}, fmt.Errorf("%w: organization %d", ErrNotFound, src)
		}
	case in.SourceFindingID > 0 || len(in.SourceAssetIDs) > 0:
		return Intake{}, fmt.Errorf("%w: source finding and assets need a source organization", ErrInvalid)
	}
	if in.SourceFindingID > 0 {
		ok, err := s.findings.InOrg(ctx, src, in.SourceFindingID)
		if err != nil {
			return Intake{}, err
		}
		if !ok {
			return Intake{}, fmt.Errorf("%w: finding %d is not a finding of organization %d", ErrInvalid, in.SourceFindingID, src)
		}
	}
	if len(in.SourceAssetIDs) > 0 {
		owned, err := s.assets.AssetsInOrg(ctx, src, in.SourceAssetIDs)
		if err != nil {
			return Intake{}, err
		}
		for _, id := range in.SourceAssetIDs {
			if !slices.Contains(owned, id) {
				return Intake{}, fmt.Errorf("%w: asset %d is not on a host of organization %d", ErrInvalid, id, src)
			}
		}
	}
	var out Intake
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		r, err := insertIntake(ctx, tx, in)
		if err != nil {
			return err
		}
		out = r
		tx.Record(intakeEntry(r, journal.OpCreated, actor, map[string]any{"rule_id": r.ExpkitRuleID, "existing_rule": s.HasRule(r.ExpkitRuleID)}))
		return nil
	})
	return out, err
}

// Approve 将待审批录入推进至 authoring 并创建编写表单会话; 对 authoring 录入再次调用会重开表单并停用归档原会话, 同规则 ID 并发 authoring 返回 ErrConflict.
func (s *Service) Approve(ctx context.Context, actor journal.Actor, id int64, note string) (Intake, error) {
	unlock := s.lockIntake(id)
	defer unlock()
	note = strings.TrimSpace(note)
	cur, err := s.intakes.Get(ctx, id)
	if err != nil {
		return Intake{}, err
	}
	reopen := false
	switch cur.Status {
	case IntakeStatusPending:
		err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
			r, err := s.intakes.approveTx(ctx, tx, id, note)
			if err != nil {
				return err
			}
			cur = r
			tx.Record(intakeEntry(r, journal.OpApproved, actor, withNote(map[string]any{}, note)))
			return nil
		})
		if err != nil {
			return Intake{}, err
		}
	case IntakeStatusAuthoring:
		reopen = true
	default:
		return Intake{}, fmt.Errorf("%w: intake %d is %s", ErrIntakeClosed, id, cur.Status)
	}
	formID, err := s.forms.StartForm(ctx, organization.AuthorWorkspaceID, authorRole, formatAuthorInput(cur, note))
	if err != nil {
		return Intake{}, fmt.Errorf("start the rule authoring form for intake %d: %w", id, err)
	}
	old := cur.FormSessionID
	var out Intake
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		r, ok, err := s.intakes.setFormTx(ctx, tx, id, old, formID)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: intake %d changed while its authoring form started", ErrConflict, id)
		}
		out = r
		if reopen {
			tx.Record(intakeEntry(r, journal.OpApproved, actor, withNote(map[string]any{"retry": true}, note)))
		}
		tx.Record(intakeEntry(r, journal.OpUpdated, actor, map[string]any{"fields": []string{"form_session_id"}, "form_session_id": formID}))
		return nil
	})
	if err != nil {
		s.retireForm(context.WithoutCancel(ctx), formID)
		return Intake{}, err
	}
	if reopen && old > 0 {
		s.retireForm(context.WithoutCancel(ctx), old)
	}
	return out, nil
}

func (s *Service) retireForm(ctx context.Context, sessionID int64) {
	if err := errors.Join(s.forms.StopSession(ctx, sessionID), s.forms.ArchiveSession(ctx, sessionID)); err != nil {
		slog.Warn("retire an expkit intake form session failed", "session_id", sessionID, "err", err)
	}
}

// Reject 驳回 pending (stage=review) 或 authoring (stage=final) 录入; 其余状态返回 ErrIntakeClosed, 关联表单由流水反应收起.
func (s *Service) Reject(ctx context.Context, actor journal.Actor, id int64, note string) (Intake, error) {
	unlock := s.lockIntake(id)
	defer unlock()
	note = strings.TrimSpace(note)
	var out Intake
	err := s.journal.InTx(ctx, func(tx *journal.Tx) error {
		cur, err := s.intakes.getForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		stage := "review"
		switch cur.Status {
		case IntakeStatusPending:
		case IntakeStatusAuthoring:
			stage = "final"
		default:
			return fmt.Errorf("%w: intake %d is already %s", ErrIntakeClosed, id, cur.Status)
		}
		r, err := s.intakes.rejectTx(ctx, tx, id, note)
		if err != nil {
			return err
		}
		out = r
		tx.Record(intakeEntry(r, journal.OpRejected, actor, withNote(map[string]any{"stage": stage}, note)))
		return nil
	})
	return out, err
}

// Snapshot 读取 authoring 录入的表单草稿列表及校验结果, SHA256 指向最新一份草稿.
func (s *Service) Snapshot(ctx context.Context, id int64) (IntakeSnapshot, error) {
	cur, err := s.intakes.Get(ctx, id)
	if err != nil {
		return IntakeSnapshot{}, err
	}
	if cur.Status != IntakeStatusAuthoring || cur.FormSessionID <= 0 {
		return IntakeSnapshot{}, fmt.Errorf("%w: intake %d is %s without an authoring form", ErrIntakeClosed, id, cur.Status)
	}
	items, err := s.forms.FormSnapshot(ctx, cur.FormSessionID)
	if err != nil {
		return IntakeSnapshot{}, err
	}
	out := IntakeSnapshot{Items: []SnapshotItem{}}
	for _, raw := range items {
		d, sum, err := snapshotSHA(raw)
		if err != nil {
			continue
		}
		item := SnapshotItem{Draft: d}
		if val, err := s.ValidateDraft(ctx, d); err != nil {
			item.Error = err.Error()
		} else {
			item.Validation = &val
		}
		out.SHA256, out.Items = sum, append(out.Items, item)
	}
	return out, nil
}

func (s *Service) reviewedDraft(ctx context.Context, sessionID int64, sum string) (ExpkitDraft, error) {
	sum = strings.ToLower(strings.TrimSpace(sum))
	if sum == "" {
		return ExpkitDraft{}, fmt.Errorf("%w: sha256 of the reviewed snapshot is required", ErrInvalid)
	}
	items, err := s.forms.FormSnapshot(ctx, sessionID)
	if err != nil {
		return ExpkitDraft{}, err
	}
	for _, raw := range items {
		if d, got, err := snapshotSHA(raw); err == nil && got == sum {
			return d, nil
		}
	}
	return ExpkitDraft{}, fmt.Errorf("%w: form session %d has no snapshot with sha256 %s; review the current snapshot again", ErrSnapshotChanged, sessionID, sum)
}

// Install 按表单快照中匹配 in.SHA256 的草稿安装规则并推进录入至 installed: 规则忙时返回 ErrRuleBusy, 先幂等落盘再事务落库并记录流水.
func (s *Service) Install(ctx context.Context, actor journal.Actor, id int64, in InstallInput) (IntakeInstall, error) {
	unlock := s.lockIntake(id)
	defer unlock()
	cur, err := s.intakes.Get(ctx, id)
	if err != nil {
		return IntakeInstall{}, err
	}
	if cur.Status != IntakeStatusAuthoring || cur.FormSessionID <= 0 {
		return IntakeInstall{}, fmt.Errorf("%w: intake %d is %s; only an intake in authoring with a form session installs", ErrIntakeClosed, id, cur.Status)
	}
	draft, err := s.reviewedDraft(ctx, cur.FormSessionID, in.SHA256)
	if err != nil {
		return IntakeInstall{}, err
	}
	cp, _, digest, err := s.compileDraft(draft)
	if err != nil {
		return IntakeInstall{}, err
	}
	ruleID := cp.profile.ID
	draft.ID = ruleID
	lock := s.ruleLock(ruleID)
	if !lock.TryLock() {
		return IntakeInstall{}, fmt.Errorf("%w: rule %q is running or being installed", ErrRuleBusy, ruleID)
	}
	defer lock.Unlock()
	res, err := s.installOnce(ctx, draft, digest, in.AllowOverride)
	if err != nil {
		return IntakeInstall{}, err
	}
	sum := strings.ToLower(strings.TrimSpace(in.SHA256))
	out := IntakeInstall{InstallResult: res}
	err = s.journal.InTx(ctx, func(tx *journal.Tx) error {
		r, err := s.intakes.installTx(ctx, tx, id, ruleID, sum, strings.TrimSpace(in.Note))
		if err != nil {
			return err
		}
		out.Intake = r
		detail := map[string]any{"rule_id": ruleID, "sha256": sum}
		if cur.ExpkitRuleID != ruleID {
			detail["from_rule_id"] = cur.ExpkitRuleID
		}
		tx.Record(intakeEntry(r, journal.OpInstalled, actor, detail))
		tx.Record(journal.Entry{Kind: journal.KindExpkitRule, EntityID: ruleID, Op: journal.OpInstalled, Actor: actor,
			Detail: map[string]any{"intake_id": id, "sha256": sum, "override": res.Overrode}})
		return nil
	})
	if err != nil {
		return IntakeInstall{}, err
	}
	return out, nil
}

// installOnce 幂等写入用户规则目录: 已有用户规则内容摘要一致时跳过写盘.
func (s *Service) installOnce(ctx context.Context, draft ExpkitDraft, digest string, allowOverride bool) (InstallResult, error) {
	if src, err := s.ReadSource(ctx, draft.ID); err == nil && !src.Builtin && computeDraftHash(src.ProfileYAML, src.Files) == digest {
		detail, err := s.Get(ctx, draft.ID)
		if err != nil {
			return InstallResult{}, err
		}
		return InstallResult{Detail: detail, ContentSHA256: digest}, nil
	}
	return s.installDraft(ctx, draft, allowOverride)
}

// CloseIntakeForm 幂等停用并归档已驳回或已安装录入的表单会话, 由流水反应调用.
func (s *Service) CloseIntakeForm(ctx context.Context, id int64) error {
	cur, err := s.intakes.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil
		}
		return err
	}
	if cur.FormSessionID <= 0 || (cur.Status != IntakeStatusRejected && cur.Status != IntakeStatusInstalled) {
		return nil
	}
	return errors.Join(s.forms.StopSession(ctx, cur.FormSessionID), s.forms.ArchiveSession(ctx, cur.FormSessionID))
}

// RewriteIntakeAssetRefsTx 在资产删除或归并事务内按 remap 重写录入的 source_asset_ids (映射为 0 时移除), 并记录 expkit_intake.updated.
func (s *Service) RewriteIntakeAssetRefsTx(ctx context.Context, tx *journal.Tx, actor journal.Actor, remap map[int64]int64) error {
	if len(remap) == 0 {
		return nil
	}
	keys := make([]int64, 0, len(remap))
	for k := range remap {
		keys = append(keys, k)
	}
	rows, err := s.intakes.rewriteAssetsTx(ctx, tx, keys, remap)
	if err != nil {
		return err
	}
	for _, r := range rows {
		tx.Record(intakeEntry(r, journal.OpUpdated, actor, map[string]any{"fields": []string{"source_asset_ids"}}))
	}
	return nil
}

func normalizeIntake(in CreateIntakeInput) (CreateIntakeInput, error) {
	in.ExpkitRuleID = strings.TrimSpace(in.ExpkitRuleID)
	if err := ValidateRuleID(in.ExpkitRuleID); err != nil {
		return in, err
	}
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return in, fmt.Errorf("%w: title is required", ErrInvalid)
	}
	in.Vulnerability = strings.TrimSpace(in.Vulnerability)
	if in.Vulnerability == "" {
		return in, fmt.Errorf("%w: vulnerability mechanism description is required", ErrInvalid)
	}
	in.Rationale = strings.TrimSpace(in.Rationale)
	in.FingerprintHint = strings.TrimSpace(in.FingerprintHint)
	in.ReproductionMD = strings.TrimSpace(in.ReproductionMD)
	in.TargetHint = strings.TrimSpace(in.TargetHint)
	in.SourceOrganizationID = max(0, in.SourceOrganizationID)
	in.SourceSessionID = max(0, in.SourceSessionID)
	in.SourceFindingID = max(0, in.SourceFindingID)
	assetIDs := []int64{}
	for _, id := range in.SourceAssetIDs {
		if id > 0 && !slices.Contains(assetIDs, id) {
			assetIDs = append(assetIDs, id)
		}
	}
	in.SourceAssetIDs = assetIDs
	return in, nil
}

func (s *intakeStore) getForUpdate(ctx context.Context, tx *journal.Tx, id int64) (Intake, error) {
	r, err := scanIntake(tx.QueryRowContext(ctx, `SELECT `+intakeCols+` FROM expkit_intakes WHERE id = $1 FOR UPDATE`, id).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Intake{}, fmt.Errorf("%w: intake %d", ErrNotFound, id)
	}
	return r, err
}

func (s *intakeStore) approveTx(ctx context.Context, tx *journal.Tx, id int64, note string) (Intake, error) {
	r, err := scanIntake(tx.QueryRowContext(ctx, `
		UPDATE expkit_intakes
		SET status = $2, review_note = $3, updated_at = NOW()
		WHERE id = $1 AND status = $4
		RETURNING `+intakeCols,
		id, IntakeStatusAuthoring, note, IntakeStatusPending,
	).Scan)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return Intake{}, fmt.Errorf("%w: intake %d status changed concurrently", ErrConflict, id)
	case pgdb.IsUniqueViolation(err):
		return Intake{}, fmt.Errorf("%w: the rule already has an intake in authoring", ErrConflict)
	}
	return r, err
}

func (s *intakeStore) setFormTx(ctx context.Context, tx *journal.Tx, id, old, form int64) (Intake, bool, error) {
	r, err := scanIntake(tx.QueryRowContext(ctx, `
		UPDATE expkit_intakes SET form_session_id = $2, updated_at = NOW()
		WHERE id = $1 AND status = $3 AND form_session_id = $4
		RETURNING `+intakeCols,
		id, form, IntakeStatusAuthoring, old,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Intake{}, false, nil
	}
	return r, err == nil, err
}

func (s *intakeStore) rejectTx(ctx context.Context, tx *journal.Tx, id int64, note string) (Intake, error) {
	return scanIntake(tx.QueryRowContext(ctx, `
		UPDATE expkit_intakes
		SET status = $2, decision_note = $3, updated_at = NOW()
		WHERE id = $1
		RETURNING `+intakeCols,
		id, IntakeStatusRejected, note,
	).Scan)
}

func (s *intakeStore) installTx(ctx context.Context, tx *journal.Tx, id int64, ruleID, sum, note string) (Intake, error) {
	r, err := scanIntake(tx.QueryRowContext(ctx, `
		UPDATE expkit_intakes
		SET status = $2, expkit_rule_id = $3, installed_sha256 = $4, decision_note = $6, updated_at = NOW()
		WHERE id = $1 AND status = $5
		RETURNING `+intakeCols,
		id, IntakeStatusInstalled, ruleID, sum, IntakeStatusAuthoring, note,
	).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Intake{}, fmt.Errorf("%w: intake %d left authoring while its rule installed", ErrIntakeClosed, id)
	}
	return r, err
}

func (s *intakeStore) byFormSession(ctx context.Context, sessionID int64) (Intake, bool, error) {
	r, err := scanIntake(s.db.QueryRowContext(ctx, `
		SELECT `+intakeCols+` FROM expkit_intakes WHERE form_session_id = $1 AND status = $2 ORDER BY id DESC LIMIT 1`,
		sessionID, IntakeStatusAuthoring).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return Intake{}, false, nil
	}
	return r, err == nil, err
}

func (s *intakeStore) rewriteAssetsTx(ctx context.Context, tx *journal.Tx, keys []int64, remap map[int64]int64) ([]Intake, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, source_asset_ids FROM expkit_intakes WHERE source_asset_ids && $1 ORDER BY id FOR UPDATE`, keys)
	if err != nil {
		return nil, err
	}
	type ref struct {
		id  int64
		ids []int64
	}
	var refs []ref
	for rows.Next() {
		var r ref
		if err := rows.Scan(&r.id, pgtype.NewMap().SQLScanner(&r.ids)); err != nil {
			rows.Close()
			return nil, err
		}
		refs = append(refs, r)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, err
	}
	var out []Intake
	for _, r := range refs {
		next := []int64{}
		for _, id := range r.ids {
			if to, ok := remap[id]; ok {
				id = to
			}
			if id > 0 && !slices.Contains(next, id) {
				next = append(next, id)
			}
		}
		if slices.Equal(next, r.ids) {
			continue
		}
		in, err := scanIntake(tx.QueryRowContext(ctx, `
			UPDATE expkit_intakes SET source_asset_ids = $2, updated_at = NOW() WHERE id = $1 RETURNING `+intakeCols,
			r.id, next).Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}
