package organization

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/rule"
)

func openDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	db, err := pgdb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgdb.Open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

var admin = journal.User("admin")

type fakeParticipant struct {
	calls  []int64
	counts map[string]int64
	items  map[string]any
	err    error
	sql    string
}

func (p *fakeParticipant) OrganizationDeletingTx(ctx context.Context, tx *journal.Tx, orgID int64, by journal.Actor) (map[string]int64, error) {
	p.calls = append(p.calls, orgID)
	if p.sql != "" {
		if _, err := tx.ExecContext(ctx, p.sql, orgID); err != nil {
			return nil, err
		}
	}
	return p.counts, p.err
}

func (p *fakeParticipant) OrganizationDeletionPreview(context.Context, int64) (map[string]int64, map[string]any, error) {
	return p.counts, p.items, nil
}

func newService(t *testing.T, parts []DeletionParticipant) (*Service, *journal.Writer, *sql.DB) {
	db := openDB(t)
	w := journal.NewWriter(db, nil, nil)
	return NewService(db, w, parts), w, db
}

func uniqueName(prefix string) string { return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()) }

func entries(t *testing.T, w *journal.Writer, kind journal.Kind, id int64) []journal.Committed {
	t.Helper()
	got, err := w.Entries(context.Background(), journal.Query{Kind: kind, EntityID: journal.ID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func onlyOp(t *testing.T, got []journal.Committed, op journal.Op) journal.Committed {
	t.Helper()
	if len(got) != 1 || got[0].Entry.Op != op {
		t.Fatalf("journal = %+v, want one %s entry", got, op)
	}
	return got[0]
}

// TestOrganizationCreateClonesGlobalExclusionsInOneTransaction: 新组织在同一事务里拿到全局模板, 记一条 (organization, created);
// 重名 409 带已有组织的编号, 不记流水.
func TestOrganizationCreateClonesGlobalExclusionsInOneTransaction(t *testing.T) {
	svc, w, db := newService(t, nil)
	ctx := context.Background()
	pattern := fmt.Sprintf("tmpl-%d.example", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, `INSERT INTO exclusions (organization_id, kind, pattern) VALUES (0, 'domain', $1)`, pattern); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM exclusions WHERE pattern = $1`, pattern)
	})

	org, err := svc.Create(ctx, admin, uniqueName("OrgCreate"), " desc ")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	var cloned int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM exclusions WHERE organization_id = $1 AND pattern = $2`, org.ID, pattern).Scan(&cloned); err != nil || cloned != 1 {
		t.Fatalf("cloned template rule = %d, %v; want 1", cloned, err)
	}
	e := onlyOp(t, entries(t, w, journal.KindOrganization, org.ID), journal.OpCreated)
	if e.Entry.OrganizationID != org.ID || e.Entry.Actor != admin || e.Entry.Detail["exclusions_cloned"].(float64) < 1 {
		t.Fatalf("created entry = %+v", e.Entry)
	}
	if got := entries(t, w, journal.KindExclusion, 0); len(got) != 0 {
		t.Fatalf("cloned rules recorded their own entries: %+v", got)
	}

	_, err = svc.Create(ctx, admin, strings.ToUpper(org.Name), "")
	var conflict ConflictError
	if !errors.As(err, &conflict) || conflict.Key != "organization.nameConflict" || conflict.Args["id"] != org.ID {
		t.Fatalf("duplicate create = %v, want organization.nameConflict with id %d", err, org.ID)
	}
	if len(entries(t, w, journal.KindOrganization, org.ID)) != 1 {
		t.Fatal("the rejected duplicate recorded an entry")
	}
}

// TestOrganizationUpdateUnchangedValuesIsNoop: 给出的值与现值相同是空操作 (不改 updated_at, 不记流水); 补丁只写给出的字段.
func TestOrganizationUpdateUnchangedValuesIsNoop(t *testing.T) {
	svc, w, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("OrgUpdate"), "first")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	same := org.Name
	got, err := svc.Update(ctx, admin, org.ID, OrganizationPatch{Name: &same})
	if err != nil || !got.UpdatedAt.Equal(org.UpdatedAt) {
		t.Fatalf("no-op update = %+v, %v; want updated_at unchanged", got, err)
	}
	desc := "second"
	got, err = svc.Update(ctx, admin, org.ID, OrganizationPatch{Description: &desc})
	if err != nil || got.Name != org.Name || got.Description != "second" {
		t.Fatalf("patch = %+v, %v; want the name kept and the new description", got, err)
	}
	all := entries(t, w, journal.KindOrganization, org.ID)
	if len(all) != 2 || all[1].Entry.Op != journal.OpUpdated || fmt.Sprint(all[1].Entry.Detail["fields"]) != "[description]" {
		t.Fatalf("journal = %+v, want created then updated {fields: [description]}", all)
	}
	if _, err := svc.Update(ctx, admin, -1, OrganizationPatch{Description: &desc}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("update of a missing organization = %v", err)
	}
}

// TestOrganizationDeleteRunsParticipantsInOneTransaction: 参与方在组织行删除之前执行, 计数进 detail; 任何一个失败时整体回滚.
func TestOrganizationDeleteRunsParticipantsInOneTransaction(t *testing.T) {
	failing := &fakeParticipant{err: errors.New("boom")}
	ok := &fakeParticipant{counts: map[string]int64{"surveys_cancelled": 2}, sql: `SELECT id FROM organizations WHERE id = $1`}
	svc, w, db := newService(t, []DeletionParticipant{ok, failing})
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("OrgDelete"), "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "203.0.113.7"}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, admin, org.ID); err == nil || err.Error() != "boom" {
		t.Fatalf("delete with a failing participant = %v", err)
	}
	if _, err := svc.Get(ctx, org.ID); err != nil {
		t.Fatalf("organization gone after a rolled-back delete: %v", err)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "203.0.113.7"); m == nil {
		t.Fatal("the organization's exclusions were deleted by a rolled-back delete")
	}

	failing.err = nil
	if err := svc.Delete(ctx, admin, org.ID); err != nil {
		t.Fatal(err)
	}
	if len(ok.calls) != 2 || ok.calls[1] != org.ID {
		t.Fatalf("participant calls = %v", ok.calls)
	}
	var left int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM exclusions WHERE organization_id = $1`, org.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("exclusions left = %d, %v", left, err)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "203.0.113.7"); m != nil {
		t.Fatal("the exclusion cache still matches after the delete")
	}
	all := entries(t, w, journal.KindOrganization, org.ID)
	e := all[len(all)-1].Entry
	counts, _ := e.Detail["counts"].(map[string]any)
	if e.Op != journal.OpDeleted || e.Detail["name"] != org.Name || counts["surveys_cancelled"] != float64(2) || counts["exclusions"].(float64) < 1 {
		t.Fatalf("deleted entry = %+v", e)
	}
	if err := svc.Delete(ctx, admin, org.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("repeated delete = %v, want not found", err)
	}
	if err := svc.Delete(ctx, admin, AuthorWorkspaceID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleting the author workspace = %v", err)
	}
}

// TestDeletePreviewMergesParticipants: 预览带本组织的排除规则数与各参与方的计数和点名, 不改任何东西.
func TestDeletePreviewMergesParticipants(t *testing.T) {
	resources := &fakeParticipant{counts: map[string]int64{"resources": 3}}
	bridges := &fakeParticipant{counts: map[string]int64{"bridges": 1}, items: map[string]any{"unavailable_global_bridges": []string{"egress"}}}
	svc, _, _ := newService(t, []DeletionParticipant{resources, bridges})
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("OrgPreview"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	p, err := svc.DeletePreview(ctx, org.ID)
	if err != nil || p.Organization.ID != org.ID || p.Counts["resources"] != 3 || p.Counts["bridges"] != 1 || p.Counts["exclusions"] < 1 ||
		fmt.Sprint(p.Items["unavailable_global_bridges"]) != "[egress]" {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if len(resources.calls) != 0 {
		t.Fatalf("the preview ran a deletion: %v", resources.calls)
	}
}

// TestExclusionCreateIsIdempotentByNaturalKey: 同一作用域的同类同模式规则只建一次, 撞上的是空操作 (created = false, 不记流水);
// 不存在的组织 404.
func TestExclusionCreateIsIdempotentByNaturalKey(t *testing.T) {
	svc, w, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclCreate"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	first, created, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "198.51.100.9", Reason: "customer"})
	if err != nil || !created || first.Pattern != "198.51.100.9/32" {
		t.Fatalf("create = %+v, %v, %v", first, created, err)
	}
	again, created, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "198.51.100.9/32"})
	if err != nil || created || again.ID != first.ID {
		t.Fatalf("repeat = %+v, %v, %v; want the existing rule", again, created, err)
	}
	e := onlyOp(t, entries(t, w, journal.KindExclusion, first.ID), journal.OpCreated)
	if e.Entry.OrganizationID != org.ID || e.Entry.Detail["via"] != "api" || e.Entry.Detail["pattern"] != "198.51.100.9/32" {
		t.Fatalf("created entry = %+v", e.Entry)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "198.51.100.9"); m == nil {
		t.Fatal("the new rule is not in effect after the commit")
	}
	if _, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: 1 << 50, Pattern: "198.51.100.9"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("create for a missing organization = %v", err)
	}
}

// TestExclusionUpdateIsPatchWithExplicitClear: 缺省的字段保留, reason "" 与 expires_at null 清空, 合并后无变化不记流水, 作用域不能改.
func TestExclusionUpdateIsPatchWithExplicitClear(t *testing.T) {
	svc, w, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclPatch"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	exp := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	e, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "192.0.2.0/24", Category: "legal", Reason: "contract", ExpiresAt: &exp})
	if err != nil {
		t.Fatal(err)
	}
	off := false
	got, err := svc.UpdateExclusion(ctx, admin, e.ID, ExclusionPatch{Enabled: &off})
	if err != nil || got.Enabled || got.Reason != "contract" || got.Category != "legal" || got.ExpiresAt == nil {
		t.Fatalf("enable-only patch = %+v, %v; want the other fields kept", got, err)
	}
	var p ExclusionPatch
	if err := json.Unmarshal([]byte(`{"reason": "", "expires_at": null}`), &p); err != nil {
		t.Fatal(err)
	}
	got, err = svc.UpdateExclusion(ctx, admin, e.ID, p)
	if err != nil || got.Reason != "" || got.ExpiresAt != nil || got.Enabled {
		t.Fatalf("clear patch = %+v, %v; want reason and expiry cleared", got, err)
	}
	if _, err := svc.UpdateExclusion(ctx, admin, e.ID, p); err != nil {
		t.Fatal(err)
	}
	all := entries(t, w, journal.KindExclusion, e.ID)
	if len(all) != 3 || fmt.Sprint(all[2].Entry.Detail["fields"]) != "[reason expires_at]" {
		t.Fatalf("journal = %+v, want created and two updates (the repeat is a no-op)", all)
	}
	dup, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "192.0.3.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	pattern := "192.0.2.0/24"
	var conflict ConflictError
	if _, err := svc.UpdateExclusion(ctx, admin, dup.ID, ExclusionPatch{Pattern: &pattern}); !errors.As(err, &conflict) || conflict.Key != "exclusion.duplicate" {
		t.Fatalf("patch onto another rule's pattern = %v", err)
	}
}

// TestExclusionDeleteIsJournaled: 删除 (放宽授权边界) 留痕, 提交后不再命中; 重复删除 404.
func TestExclusionDeleteIsJournaled(t *testing.T) {
	svc, w, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclDelete"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	e, _, err := svc.CreateExclusion(ctx, admin, ExclusionInput{OrganizationID: org.ID, Pattern: "evil.example"})
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "evil.example"); m == nil {
		t.Fatal("rule not in effect")
	}
	if _, err := svc.DeleteExclusion(ctx, admin, e.ID); err != nil {
		t.Fatal(err)
	}
	all := entries(t, w, journal.KindExclusion, e.ID)
	if len(all) != 2 || all[1].Entry.Op != journal.OpDeleted || all[1].Entry.Detail["pattern"] != "evil.example" {
		t.Fatalf("journal = %+v", all)
	}
	if m, _ := svc.MatchExclusion(ctx, org.ID, rule.ExclusionActionAll, "evil.example"); m != nil {
		t.Fatal("deleted rule still matches")
	}
	var nf NotFoundError
	if _, err := svc.DeleteExclusion(ctx, admin, e.ID); !errors.As(err, &nf) {
		t.Fatalf("repeated delete = %v", err)
	}
}

// TestExclusionImportReportsLinesAndCreatesInOneTransaction: 无效行逐行报错, 已有的报已存在, 新建的各记一条 {via: import}; 再导入
// 一次全部已存在且不记流水.
func TestExclusionImportReportsLinesAndCreatesInOneTransaction(t *testing.T) {
	svc, w, _ := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclImport"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	lines := "# customer list\n10.20.0.0/16 # office\nnot a pattern!!\n10.20.0.0/16\nshop.example\n"
	items, err := svc.ImportExclusions(ctx, admin, ExclusionImport{OrganizationID: org.ID, Lines: lines, Reason: "imported"})
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 4 || !items[0].Created || items[0].Exclusion.Reason != "office" || items[1].Error == "" || items[2].Created || !items[3].Created {
		t.Fatalf("items = %+v", items)
	}
	got, err := w.Entries(ctx, journal.Query{OrganizationID: org.ID, Kind: journal.KindExclusion})
	if err != nil || len(got) != 2 || got[0].Entry.Detail["via"] != "import" {
		t.Fatalf("journal = %+v, %v; want two import entries", got, err)
	}
	again, err := svc.ImportExclusions(ctx, admin, ExclusionImport{OrganizationID: org.ID, Lines: lines})
	if err != nil || again[0].Created || again[3].Created {
		t.Fatalf("re-import = %+v, %v", again, err)
	}
	if got, _ := w.Entries(ctx, journal.Query{OrganizationID: org.ID, Kind: journal.KindExclusion}); len(got) != 2 {
		t.Fatalf("re-import recorded entries: %+v", got)
	}
}

// TestCloneGlobalExclusionsRecordsEachNewRule: 补齐全局模板时每条新规则记一条 {via: clone}, 已有的不动.
func TestCloneGlobalExclusionsRecordsEachNewRule(t *testing.T) {
	svc, w, db := newService(t, nil)
	ctx := context.Background()
	org, err := svc.Create(ctx, admin, uniqueName("ExclClone"), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = svc.Delete(context.Background(), admin, org.ID) })
	pattern := fmt.Sprintf("late-%d.example", time.Now().UnixNano())
	if _, err := db.ExecContext(ctx, `INSERT INTO exclusions (organization_id, kind, pattern) VALUES (0, 'domain', $1)`, pattern); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM exclusions WHERE pattern = $1`, pattern)
	})
	n, err := svc.CloneGlobalExclusions(ctx, admin, org.ID)
	if err != nil || n != 1 {
		t.Fatalf("clone = %d, %v; want the one late template rule", n, err)
	}
	got, _ := w.Entries(ctx, journal.Query{OrganizationID: org.ID, Kind: journal.KindExclusion})
	if len(got) != 1 || got[0].Entry.Detail["via"] != "clone" || got[0].Entry.Detail["pattern"] != pattern {
		t.Fatalf("journal = %+v", got)
	}
	if n, err := svc.CloneGlobalExclusions(ctx, admin, org.ID); err != nil || n != 0 {
		t.Fatalf("second clone = %d, %v", n, err)
	}
}
