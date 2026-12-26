package router

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func TestExpkitListAndDetailRoutes(t *testing.T) {
	bundledDir := t.TempDir()
	runtimeDir := t.TempDir()

	writeProfile := func(base, id, content string) {
		t.Helper()
		dir := filepath.Join(base, id)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeProfile(bundledDir, "sample-builtin", `version: 2
id: sample-builtin
name: Sample Builtin Rule
description: Bundled check rule
severity: high
category: injection
tags: [sample, demo]
fingerprint: 'http.body.title="Sample"'
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
  schemes: [http, https]
ports: []
timeout: 30
`)
	writeProfile(expkit.RulesDir(runtimeDir), "sample-user", `version: 2
id: sample-user
name: Sample User Rule
description: User custom rule
severity: medium
category: cryptographic-failures
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
ports: []
`)

	e := newE2EWith(t, e2eOptions{noDeliver: true, infra: func(in *wiring.Infra) { in.Home, in.ExpkitRulesDir = runtimeDir, bundledDir }})
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+e.token)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}

	// 1. List returns both built-in and custom rules with builtin flags
	rec := get("/api/v1/expkit/rules")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/expkit/rules status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var listEnv struct {
		Data expkit.SearchPage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listEnv); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if listEnv.Data.Total != 2 || len(listEnv.Data.Items) != 2 {
		t.Fatalf("unexpected list: %+v", listEnv.Data)
	}
	byID := map[string]expkit.Entry{}
	for _, it := range listEnv.Data.Items {
		byID[it.ID] = it
	}
	if !byID["sample-builtin"].Builtin || byID["sample-user"].Builtin {
		t.Fatalf("unexpected builtin flags: %+v", byID)
	}

	// 2. Detail returns full profile including entrypoint
	rec = get("/api/v1/expkit/rules/sample-builtin")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/expkit/rules/sample-builtin status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var detailEnv struct {
		Data expkit.RuleDetail `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &detailEnv); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if !detailEnv.Data.Builtin || detailEnv.Data.ID != "sample-builtin" || len(detailEnv.Data.Entrypoint) != 2 {
		t.Fatalf("unexpected detail: %+v", detailEnv.Data)
	}

	// 3. Unknown rule returns 404
	rec = get("/api/v1/expkit/rules/does-not-exist")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("GET unknown expkit rule status = %d, want 404", rec.Code)
	}

	// 4. Source endpoint returns profile.yaml + script text
	if err := os.WriteFile(filepath.Join(bundledDir, "sample-builtin", "main.py"), []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rec = get("/api/v1/expkit/rules/sample-builtin/source")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET source status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var srcEnv struct {
		Data expkit.ExistingRuleSource `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &srcEnv); err != nil {
		t.Fatalf("decode source: %v", err)
	}
	if srcEnv.Data.ID != "sample-builtin" || !srcEnv.Data.Builtin || len(srcEnv.Data.Files) != 1 || srcEnv.Data.Files[0].Path != "main.py" {
		t.Fatalf("unexpected rule source: %+v", srcEnv.Data)
	}
}

// TestExpkitLearningHTTPFlow：录入 -> 批准（开编写表单；同一规则已在编写时 409）-> 编写会话交出草稿 -> 按快照的摘要安装（撞内置规则
// 时要 allow_override）-> 录入 installed，表单由反应收起；驳回另一条。每步记流水。
func TestExpkitLearningHTTPFlow(t *testing.T) {
	bundledDir := t.TempDir()
	runtimeDir := t.TempDir()
	ruleID := fmt.Sprintf("http-learn-%d", time.Now().UnixNano())

	// Pre-install a built-in rule with the same ruleID to test collision + allow_override + rename flow
	builtinDir := filepath.Join(bundledDir, ruleID)
	if err := os.MkdirAll(builtinDir, 0o755); err != nil {
		t.Fatal(err)
	}
	builtinProfile := fmt.Sprintf(`version: 2
id: %s
name: Builtin Rule
description: Old builtin check
severity: medium
category: security-misconfiguration
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
  schemes: [http, https]
`, ruleID)
	if err := os.WriteFile(filepath.Join(builtinDir, "profile.yaml"), []byte(builtinProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(builtinDir, "main.py"), []byte("print('old')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	e := newE2EWith(t, e2eOptions{infra: func(in *wiring.Infra) { in.Home, in.ExpkitRulesDir = runtimeDir, bundledDir }})
	call := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+e.token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create two intakes with the same expkit_rule_id
	r1Rec := call(http.MethodPost, "/api/v1/expkit/intakes", expkit.CreateIntakeInput{
		ExpkitRuleID:  ruleID,
		Title:         "Upgrade check",
		Vulnerability: "Detects exposed admin panel",
	})
	if r1Rec.Code != http.StatusCreated {
		t.Fatalf("POST /intakes status = %d, body = %s", r1Rec.Code, r1Rec.Body.String())
	}
	var r1Env struct {
		Data expkit.Intake `json:"data"`
	}
	_ = json.Unmarshal(r1Rec.Body.Bytes(), &r1Env)

	r2Rec := call(http.MethodPost, "/api/v1/expkit/intakes", expkit.CreateIntakeInput{
		ExpkitRuleID:  ruleID,
		Title:         "Duplicate intake",
		Vulnerability: "Competing intake",
	})
	if r2Rec.Code != http.StatusCreated {
		t.Fatalf("POST second /intakes status = %d", r2Rec.Code)
	}
	var r2Env struct {
		Data expkit.Intake `json:"data"`
	}
	_ = json.Unmarshal(r2Rec.Body.Bytes(), &r2Env)

	// The list pages like the fingerprint intakes; the source session is the server's to set
	listRec := call(http.MethodGet, "/api/v1/expkit/intakes?limit=1", nil)
	var listEnv struct {
		Data httpx.Page[expkit.Intake] `json:"data"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listEnv)
	if listRec.Code != http.StatusOK || len(listEnv.Data.Items) != 1 || listEnv.Data.Total != 2 {
		t.Fatalf("GET /intakes?limit=1 = %d %s", listRec.Code, listRec.Body.String())
	}
	// Search and status narrow the list and the per-status counts alike: any keyword matches, a status filter leaves the counts alone
	totalOf := func(path string) (code, total int) {
		t.Helper()
		rec := call(http.MethodGet, path, nil)
		var env struct {
			Data httpx.Page[expkit.Intake] `json:"data"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &env)
		return rec.Code, env.Data.Total
	}
	for path, want := range map[string]int{
		"/api/v1/expkit/intakes?q=duplicate":                                         1,
		"/api/v1/expkit/intakes?q=nomatch+duplicate":                                 1,
		"/api/v1/expkit/intakes?q=nomatch":                                           0,
		"/api/v1/expkit/intakes?status=pending,authoring":                            2,
		"/api/v1/expkit/intakes?status=authoring":                                    0,
		"/api/v1/expkit/intakes?status=installed,pending&q=duplicate":                1,
		"/api/v1/expkit/intakes?status=all&q=Detects+exposed+admin":                  1,
		"/api/v1/expkit/intakes?q=" + url.QueryEscape("#"+fmt.Sprint(r2Env.Data.ID)): 1,
	} {
		if code, total := totalOf(path); code != http.StatusOK || total != want {
			t.Fatalf("GET %s = %d total %d, want 200 and %d", path, code, total, want)
		}
	}
	if code, _ := totalOf("/api/v1/expkit/intakes?status=bogus"); code != http.StatusBadRequest {
		t.Fatalf("an unknown intake status = %d, want 400", code)
	}
	for q, want := range map[string]int{"": 2, "?q=duplicate": 1, "?q=nomatch": 0} {
		var countsEnv struct {
			Data map[string]int `json:"data"`
		}
		rec := call(http.MethodGet, "/api/v1/expkit/intakes/counts"+q, nil)
		_ = json.Unmarshal(rec.Body.Bytes(), &countsEnv)
		if rec.Code != http.StatusOK || len(countsEnv.Data) != 4 || countsEnv.Data[expkit.IntakeStatusPending] != want || countsEnv.Data[expkit.IntakeStatusAuthoring] != 0 {
			t.Fatalf("GET /intakes/counts%s = %d %s, want pending %d and every status present", q, rec.Code, rec.Body.String(), want)
		}
	}
	if rec := call(http.MethodPost, "/api/v1/expkit/intakes", map[string]any{"expkit_rule_id": ruleID, "title": "x", "vulnerability": "y", "source_session_id": 9}); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /intakes with source_session_id = %d, want 400", rec.Code)
	}

	// 2. Approve intake #1 -> starts ocellus:expkit-author in AuthorWorkspaceID; approving #2 for the same expkit_rule_id returns 409
	appRec := call(http.MethodPost, fmt.Sprintf("/api/v1/expkit/intakes/%d/approve", r1Env.Data.ID), map[string]string{"note": "Keep output concise"})
	if appRec.Code != http.StatusOK {
		t.Fatalf("approve intake #1 status = %d, body = %s", appRec.Code, appRec.Body.String())
	}
	var appEnv struct {
		Data expkit.Intake `json:"data"`
	}
	_ = json.Unmarshal(appRec.Body.Bytes(), &appEnv)
	session := appEnv.Data.FormSessionID
	if started, _, _ := e.forms.seen(); session <= 0 || len(started) != 1 || started[0] != fmt.Sprintf("%d:ocellus:expkit-author", organization.AuthorWorkspaceID) {
		t.Fatalf("unexpected form launch: %v, session %d", started, session)
	}
	app2Rec := call(http.MethodPost, fmt.Sprintf("/api/v1/expkit/intakes/%d/approve", r2Env.Data.ID), map[string]string{})
	if app2Rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 approving a second intake in authoring for the same expkit_rule_id, got %d (%s)", app2Rec.Code, app2Rec.Body.String())
	}

	// 3. Validate draft detects builtin collision
	draft := expkit.ExpkitDraft{
		ID:          ruleID,
		ProfileYAML: strings.ReplaceAll(builtinProfile, "Old builtin check", "New improved check"),
		Files:       []expkit.DraftFile{{Path: "main.py", Content: "print('new')\n"}},
	}
	valRec := call(http.MethodPost, "/api/v1/expkit/validate", draft)
	if valRec.Code != http.StatusOK {
		t.Fatalf("validate status = %d, body = %s", valRec.Code, valRec.Body.String())
	}
	var valEnv struct {
		Data expkitValidateResponse `json:"data"`
	}
	_ = json.Unmarshal(valRec.Body.Bytes(), &valEnv)
	if !valEnv.Data.Valid || valEnv.Data.Existing == nil || !valEnv.Data.Existing.Builtin {
		t.Fatalf("expected builtin collision in validate response: %+v", valEnv.Data)
	}

	// 4. The authoring session hands the draft in; the snapshot carries its digest. Installing that digest without allow_override -> 409;
	// with allow_override -> 201, intake installed, its form closed by the reaction. A digest nobody reviewed -> 409 intake.snapshotChanged.
	e.forms.hand(session, draft)
	snapRec := call(http.MethodGet, fmt.Sprintf("/api/v1/expkit/intakes/%d/snapshot", r1Env.Data.ID), nil)
	var snapEnv struct {
		Data expkit.IntakeSnapshot `json:"data"`
	}
	_ = json.Unmarshal(snapRec.Body.Bytes(), &snapEnv)
	if snapRec.Code != http.StatusOK || len(snapEnv.Data.Items) != 1 || snapEnv.Data.SHA256 == "" {
		t.Fatalf("snapshot = %d %s", snapRec.Code, snapRec.Body.String())
	}
	sum := snapEnv.Data.SHA256
	installPath := fmt.Sprintf("/api/v1/expkit/intakes/%d/install", r1Env.Data.ID)
	if rec := call(http.MethodPost, installPath, map[string]any{"sha256": "0000"}); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "intake.snapshotChanged") {
		t.Fatalf("install of an unreviewed digest = %d %s", rec.Code, rec.Body.String())
	}
	noOverride := call(http.MethodPost, installPath, map[string]any{"sha256": sum, "allow_override": false})
	if noOverride.Code != http.StatusConflict {
		t.Fatalf("expected 409 without allow_override, got %d (%s)", noOverride.Code, noOverride.Body.String())
	}
	instRec := call(http.MethodPost, installPath, map[string]any{"sha256": sum, "allow_override": true, "note": "Replaces the builtin on purpose"})
	if instRec.Code != http.StatusCreated {
		t.Fatalf("install with allow_override status = %d, body = %s", instRec.Code, instRec.Body.String())
	}
	var instEnv struct {
		Data expkit.IntakeInstall `json:"data"`
	}
	_ = json.Unmarshal(instRec.Body.Bytes(), &instEnv)
	if !instEnv.Data.Overrode || instEnv.Data.Detail.Builtin || instEnv.Data.Intake.Status != expkit.IntakeStatusInstalled ||
		instEnv.Data.Intake.DecisionNote != "Replaces the builtin on purpose" {
		t.Fatalf("unexpected install response: %+v", instEnv.Data)
	}
	if strings.Contains(instRec.Body.String(), "approved_by") || strings.Contains(instRec.Body.String(), "decided_by") {
		t.Fatalf("intake responses carry no approver columns: %s", instRec.Body.String())
	}
	e.settle(t)
	if _, _, archived := e.forms.seen(); !slices.Contains(archived, session) {
		t.Fatalf("expected intake form session %d archived, got %v", session, archived)
	}
	if got := ops(e.entries(t, 0, journal.KindExpkitIntake, r1Env.Data.ID)); !inOrder(got, "created", "approved", "installed") {
		t.Fatalf("intake journal = %v", got)
	}

	// 5. Reject intake #2 cleanly
	rejRec := call(http.MethodPost, fmt.Sprintf("/api/v1/expkit/intakes/%d/reject", r2Env.Data.ID), map[string]string{"note": "Duplicate"})
	if rejRec.Code != http.StatusOK {
		t.Fatalf("reject intake #2 status = %d, body = %s", rejRec.Code, rejRec.Body.String())
	}
}

// 录入的读取与列表都带出来源漏洞的标题，漏洞删除后标题仍在；没有来源漏洞的录入不带。
func TestExpkitIntakesNameTheirSourceFinding(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "intake-source")
	var f wiring.FindingView
	if code := e.do(t, http.MethodPost, "/api/v1/findings", map[string]any{
		"organization_id": org.ID, "title": "Exposed admin panel", "severity": "medium", "category": "broken-access-control",
	}, &f); code != http.StatusCreated {
		t.Fatalf("create finding = %d", code)
	}
	var sourced, plain wiring.ExpkitIntakeView
	if code := e.do(t, http.MethodPost, "/api/v1/expkit/intakes", expkit.CreateIntakeInput{
		ExpkitRuleID: "admin-panel", Title: "Admin panel", Vulnerability: "Exposed admin panel",
		SourceOrganizationID: org.ID, SourceFindingID: f.ID,
	}, &sourced); code != http.StatusCreated || sourced.SourceFindingTitle != f.Title {
		t.Fatalf("create intake = %d %+v", code, sourced)
	}
	if code := e.do(t, http.MethodPost, "/api/v1/expkit/intakes", expkit.CreateIntakeInput{
		ExpkitRuleID: "no-source", Title: "No source", Vulnerability: "None",
	}, &plain); code != http.StatusCreated || plain.SourceFindingTitle != "" {
		t.Fatalf("create intake without a finding = %d %+v", code, plain)
	}
	if code := e.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/findings/%d", f.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete finding = %d", code)
	}
	var page httpx.Page[wiring.ExpkitIntakeView]
	if code := e.do(t, http.MethodGet, "/api/v1/expkit/intakes", nil, &page); code != http.StatusOK {
		t.Fatalf("list intakes = %d", code)
	}
	listed := map[int64]string{}
	for _, in := range page.Items {
		listed[in.ID] = in.SourceFindingTitle
	}
	if title, ok := listed[plain.ID]; !ok || title != "" || listed[sourced.ID] != f.Title {
		t.Errorf("the list names the source findings %v, want %d as %q and %d without", listed, sourced.ID, f.Title, plain.ID)
	}
}
