package router

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// TestFingerprintLearningHTTPFlow: 录入 -> 第一道闸门 (批准, 开编写表单) -> 编写会话交出草稿 -> 第二道闸门按快照的摘要安装 (不收请求体
// 里的草稿); 撞名时 409, 改名的快照安装成功; 安装与驳回之后编写表单由领域反应收起. 每步记流水与操作者.
func TestFingerprintLearningHTTPFlow(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	suffix := fmt.Sprintf("ht%d", time.Now().UnixNano())
	fpName := "DemoFP " + suffix
	renamedName := "DemoFP Renamed " + suffix

	// Pre-create an existing fingerprint to verify collision detection, 409 guard, and rename
	existing, err := e.svc.Assets.CreateFingerprint(ctx, admin, asset.Fingerprint{Name: fpName, Category: "app", RuleDSL: `http.header="X-Old-Demo"`,
		Description: "Old rule", Enabled: true})
	if err != nil {
		t.Fatalf("CreateFingerprint existing: %v", err)
	}

	// 1. Create an intake
	var intake asset.FingerprintIntake
	if code, body := e.doRaw(t, http.MethodPost, "/api/v1/fingerprints/intakes", map[string]any{
		"name":        fpName,
		"category":    "app",
		"rationale":   "Improve DemoFP detection with title check",
		"dsl_hint":    `http.header="X-Demo-FP" && http.body.title="DemoFP"`,
		"evidence_md": "HTTP/1.1 200 OK\nX-Demo-FP: 2",
	}, &intake); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/fingerprints/intakes status=%d body=%s", code, body)
	}

	// 2. Gate 1: approve the intake -> starts the isolated ocellus:fingerprint-author form session
	var approved asset.FingerprintIntake
	if code, body := e.doRaw(t, http.MethodPost, fmt.Sprintf("/api/v1/fingerprints/intakes/%d/approve", intake.ID), map[string]any{"note": "Keep rule concise"}, &approved); code != http.StatusOK {
		t.Fatalf("POST approve status=%d body=%s", code, body)
	}
	session := approved.FormSessionID
	if started, _, _ := e.forms.seen(); session <= 0 || len(started) != 1 || started[0] != fmt.Sprintf("%d:ocellus:fingerprint-author", organization.AuthorWorkspaceID) {
		t.Fatalf("approve started forms %v, intake form session %d", started, session)
	}

	// 3. The authoring session hands in a draft colliding with the existing rule; the snapshot shows it with its digest
	collidingDraft := asset.FingerprintDraft{
		Name:        fpName,
		Category:    "app",
		RuleDSL:     `http.header="X-Demo-FP" && http.body.title="DemoFP"`,
		Description: "Updated DemoFP fingerprint",
	}
	e.forms.hand(session, collidingDraft)
	snapshotPath := fmt.Sprintf("/api/v1/fingerprints/intakes/%d/snapshot", intake.ID)
	var snap asset.FingerprintSnapshot
	if code, body := e.doRaw(t, http.MethodGet, snapshotPath, nil, &snap); code != http.StatusOK {
		t.Fatalf("GET snapshot status=%d body=%s", code, body)
	}
	if snap.SHA256 != asset.FingerprintDraftSHA256(collidingDraft) || len(snap.Items) != 1 || snap.Items[0].Validation == nil ||
		snap.Items[0].Validation.Existing == nil || snap.Items[0].Validation.Existing.ID != existing.ID {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// 4. Install without allow_override -> 409; an unknown digest -> 409 intake.snapshotChanged
	installPath := fmt.Sprintf("/api/v1/fingerprints/intakes/%d/install", intake.ID)
	if code, body := e.doRaw(t, http.MethodPost, installPath, map[string]any{"sha256": snap.SHA256}, nil); code != http.StatusConflict {
		t.Fatalf("expected 409 on collision without allow_override, got %d body=%s", code, body)
	}
	if code, body := e.doRaw(t, http.MethodPost, installPath, map[string]any{"sha256": "deadbeef"}, nil); code != http.StatusConflict || !strings.Contains(body, "intake.snapshotChanged") {
		t.Fatalf("install of an unreviewed digest = %d %s, want 409 intake.snapshotChanged", code, body)
	}

	// 5. The session hands in a renamed draft; installing its digest -> 201, intake installed, the form closed by the reaction
	renamedDraft := collidingDraft
	renamedDraft.Name = renamedName
	e.forms.hand(session, renamedDraft)
	if code := e.do(t, http.MethodGet, snapshotPath, nil, &snap); code != http.StatusOK || len(snap.Items) != 1 || snap.Items[0].Draft.Name != renamedName {
		t.Fatalf("snapshot after the rename = %d %+v", code, snap)
	}
	var inst asset.FingerprintInstallResult
	if code, body := e.doRaw(t, http.MethodPost, installPath, map[string]any{"sha256": snap.SHA256, "note": "Renamed to keep both"}, &inst); code != http.StatusCreated {
		t.Fatalf("expected 201 on renamed install, got %d body=%s", code, body)
	}
	if inst.Fingerprint.ID <= 0 || inst.Fingerprint.Name != renamedName || inst.Intake == nil || inst.Intake.Status != asset.FingerprintIntakeStatusInstalled ||
		inst.Intake.InstalledFingerprintID != inst.Fingerprint.ID || inst.Intake.DecisionNote != "Renamed to keep both" {
		t.Fatalf("unexpected install response: %+v", inst)
	}
	e.settle(t)
	if _, stopped, archived := e.forms.seen(); !slices.Contains(archived, session) || !slices.Contains(stopped, session) {
		t.Fatalf("the installed intake's form session must be stopped and archived, got stopped %v archived %v", stopped, archived)
	}
	if got := ops(e.entries(t, 0, journal.KindFingerprintIntake, intake.ID)); !inOrder(got, "created", "approved", "installed") {
		t.Fatalf("intake journal = %v, want created, approved, installed", got)
	}

	// 6. Rejecting another intake in authoring closes its form session through the reaction
	var second asset.FingerprintIntake
	if code := e.do(t, http.MethodPost, "/api/v1/fingerprints/intakes", map[string]any{"name": fpName, "category": "app", "rationale": "Test rejection cleanup"}, &second); code != http.StatusCreated {
		t.Fatalf("create intake #2 status=%d", code)
	}
	if code := e.do(t, http.MethodPost, fmt.Sprintf("/api/v1/fingerprints/intakes/%d/approve", second.ID), map[string]any{}, &approved); code != http.StatusOK {
		t.Fatalf("approve #2 status=%d", code)
	}
	if code := e.do(t, http.MethodPost, fmt.Sprintf("/api/v1/fingerprints/intakes/%d/reject", second.ID), map[string]any{"note": "superseded"}, nil); code != http.StatusOK {
		t.Fatalf("reject #2 status=%d", code)
	}
	e.settle(t)
	if _, stopped, _ := e.forms.seen(); !slices.Contains(stopped, approved.FormSessionID) {
		t.Fatalf("expected the rejected intake's form stopped, got %v", stopped)
	}
}

// 录入台账的搜索与分页在服务端: 关键词任一命中且命中词多的在前, 状态可逗号并列, 各状态计数随关键词而变且不受状态筛选影响.
func TestFingerprintIntakeLedgerSearchesAndCountsOnTheServer(t *testing.T) {
	e := newE2E(t)
	tag := fmt.Sprintf("ledger%d", time.Now().UnixNano())
	create := func(name, rationale string) asset.FingerprintIntake {
		t.Helper()
		var in asset.FingerprintIntake
		if code := e.do(t, http.MethodPost, "/api/v1/fingerprints/intakes", map[string]any{"name": name + " " + tag, "category": "app", "rationale": rationale}, &in); code != http.StatusCreated {
			t.Fatalf("create intake %q = %d", name, code)
		}
		return in
	}
	zebra := create("Zebra", "stripes everywhere")
	plain := create("Plain", "nothing special")

	list := func(query string) httpx.Page[asset.FingerprintIntake] {
		t.Helper()
		var page httpx.Page[asset.FingerprintIntake]
		if code := e.do(t, http.MethodGet, "/api/v1/fingerprints/intakes?"+query, nil, &page); code != http.StatusOK {
			t.Fatalf("GET intakes?%s = %d", query, code)
		}
		return page
	}
	ids := func(page httpx.Page[asset.FingerprintIntake]) []int64 {
		out := make([]int64, len(page.Items))
		for i, it := range page.Items {
			out[i] = it.ID
		}
		return out
	}
	if page := list("q=" + tag); page.Total != 2 {
		t.Fatalf("the tag matches both intakes, got %v", ids(page))
	}
	if page := list("q=" + url.QueryEscape("stripes "+tag)); !slices.Equal(ids(page), []int64{zebra.ID, plain.ID}) || page.Total != 2 {
		t.Fatalf("any keyword matches and the intake with more hits comes first, got %v (want %d then %d)", ids(page), zebra.ID, plain.ID)
	}
	if page := list("q=" + url.QueryEscape("stripes nomatch")); !slices.Equal(ids(page), []int64{zebra.ID}) {
		t.Fatalf("one matching keyword is enough, got %v", ids(page))
	}
	if page := list("q=" + url.QueryEscape("#"+fmt.Sprint(plain.ID))); !slices.Contains(ids(page), plain.ID) {
		t.Fatalf("an intake is found by its #id, got %v", ids(page))
	}
	if page := list("q=" + tag + "&limit=1&offset=1"); page.Total != 2 || len(page.Items) != 1 {
		t.Fatalf("the page slices the matches and keeps the total, got %d of %d", len(page.Items), page.Total)
	}

	counts := func(query string) map[string]int {
		t.Helper()
		var counts map[string]int
		if code := e.do(t, http.MethodGet, "/api/v1/fingerprints/intakes/counts?"+query, nil, &counts); code != http.StatusOK {
			t.Fatalf("GET intakes/counts?%s = %d", query, code)
		}
		return counts
	}
	if c := counts("q=" + tag); c[asset.FingerprintIntakeStatusPending] != 2 || len(c) != 4 {
		t.Fatalf("both intakes are pending and every status is present, got %v", c)
	}
	if c := counts("q=stripes+" + tag); c[asset.FingerprintIntakeStatusPending] != 2 {
		t.Fatalf("counts follow the same any-keyword search as the list, got %v", c)
	}
	if c := counts("q=stripes"); c[asset.FingerprintIntakeStatusPending] != 1 {
		t.Fatalf("counts narrow with the keyword, got %v", c)
	}

	if code := e.do(t, http.MethodPost, fmt.Sprintf("/api/v1/fingerprints/intakes/%d/approve", zebra.ID), map[string]any{}, nil); code != http.StatusOK {
		t.Fatalf("approve = %d", code)
	}
	if page := list("q=" + tag + "&status=authoring"); !slices.Equal(ids(page), []int64{zebra.ID}) || page.Total != 1 {
		t.Fatalf("the status filter narrows to the authoring intake, got %v", ids(page))
	}
	if page := list("q=" + tag + "&status=pending,authoring"); page.Total != 2 || ids(page)[0] != zebra.ID {
		t.Fatalf("pending and authoring together are both open and authoring comes first, got %v", ids(page))
	}
	if page := list("q=" + tag + "&status=rejected"); page.Total != 0 {
		t.Fatalf("no intake is rejected, got %v", ids(page))
	}
	if c := counts("q=" + tag); c[asset.FingerprintIntakeStatusPending] != 1 || c[asset.FingerprintIntakeStatusAuthoring] != 1 {
		t.Fatalf("counts split by status, got %v", c)
	}
	if code := e.do(t, http.MethodGet, "/api/v1/fingerprints/intakes?status=bogus", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("an unknown intake status = %d, want 400", code)
	}
}
