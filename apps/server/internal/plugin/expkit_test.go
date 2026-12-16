package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/docker"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/resource"
)

func writeTestRule(t *testing.T, home, id, profile string) {
	t.Helper()
	dir := filepath.Join(expkit.RulesDir(home), id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile.yaml"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "exploit.py"), []byte("print('ok')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestExpkitToolsSearchInfoRunAndStreaming(t *testing.T) {
	home := t.TempDir()
	writeTestRule(t, home, "cve-2026-1000", `version: 2
id: cve-2026-1000
name: Demo Auth RCE
description: Demo rule with fingerprint, payload schema and env secret
severity: critical
category: injection
tags: [demo, rce]
fingerprint: 'http.body.title="DemoApp"'
entrypoint: ["python3", "/rule/exploit.py"]
target:
  type: url
  description: Target DemoApp HTTP URL
  schemes: [http, https]
payload:
  description: Command to execute
  schema:
    type: string
    minLength: 1
env:
  API_TOKEN: ""
timeout: 30
`)

	var capturedSpec docker.RunSpec
	runner := &stubRunner{
		images: map[string]bool{"ocellus-sandbox:latest": true},
		runFn: func(_ context.Context, spec docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
			capturedSpec = spec
			if onChunk != nil {
				onChunk([]byte("probing target...\n"))
				onChunk([]byte("uid=0(root)\n"))
			}
			return docker.RunOutcome{ExitCode: 0}, nil
		},
	}

	h := newHarness(t, harnessOptions{home: home, runner: runner})
	p := h.p
	env := &stubToolEnv{sessionID: 7, workspaceID: h.org(t, "ExpkitTools").ID, outputLimit: 8000}

	// 1. Search by keyword & scheme
	searchRes := p.expkitSearchTool().Call(context.Background(), env, json.RawMessage(`{"query":"DemoApp","scheme":"https"}`))
	if searchRes.IsError {
		t.Fatalf("expkit_search failed: %s", searchRes.Output)
	}
	var page expkit.SearchPage
	if err := json.Unmarshal([]byte(searchRes.Output), &page); err != nil {
		t.Fatalf("decode search output: %v (%s)", err, searchRes.Output)
	}
	if page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != "cve-2026-1000" || !page.Items[0].ImageReady {
		t.Fatalf("unexpected search page: %+v", page)
	}

	// 2. Info
	infoRes := p.expkitGetTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000"}`))
	if infoRes.IsError {
		t.Fatalf("expkit_get failed: %s", infoRes.Output)
	}
	var detail expkit.RuleDetail
	if err := json.Unmarshal([]byte(infoRes.Output), &detail); err != nil {
		t.Fatalf("decode info output: %v (%s)", err, infoRes.Output)
	}
	if detail.ID != "cve-2026-1000" || detail.Payload == nil {
		t.Fatalf("unexpected rule detail: %+v", detail)
	}

	// 3. Run with payload -> streams live output and reports verdict + exit_code
	runRes := p.expkitRunTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000","target":"https://demo.test","payload":"id","env":{"API_TOKEN":"pub-1"}}`))
	if runRes.IsError {
		t.Fatalf("expkit_run failed: %s", runRes.Output)
	}
	if !strings.Contains(runRes.Output, "verdict=vulnerable exit_code=0 duration_ms=") || !strings.Contains(runRes.Output, "uid=0(root)") {
		t.Fatalf("unexpected run output:\n%s", runRes.Output)
	}
	snaps := env.snapshots()
	if len(snaps) == 0 || !strings.Contains(snaps[len(snaps)-1], "uid=0(root)") {
		t.Fatalf("expected live PublishOutput snapshots, got %#v", snaps)
	}
	if !strings.Contains(strings.Join(capturedSpec.Env, "\n"), "API_TOKEN=pub-1") {
		t.Fatalf("expected API_TOKEN in container env, got %v", capturedSpec.Env)
	}

	// 4. Exit code 2 -> not_vulnerable (IsError=false), exit code 1 -> error (IsError=true)
	runner.runFn = func(context.Context, docker.RunSpec, func([]byte)) (docker.RunOutcome, error) {
		return docker.RunOutcome{ExitCode: 2}, nil
	}
	notVuln := p.expkitRunTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000","target":"https://demo.test"}`))
	if notVuln.IsError || !strings.Contains(notVuln.Output, "verdict=not_vulnerable exit_code=2 duration_ms=") {
		t.Fatalf("unexpected not_vulnerable result: IsError=%v out=%s", notVuln.IsError, notVuln.Output)
	}

	runner.runFn = func(context.Context, docker.RunSpec, func([]byte)) (docker.RunOutcome, error) {
		return docker.RunOutcome{ExitCode: 1}, nil
	}
	errRun := p.expkitRunTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000","target":"https://demo.test"}`))
	if !errRun.IsError || !strings.Contains(errRun.Output, "verdict=error exit_code=1") {
		t.Fatalf("unexpected error exit result: IsError=%v out=%s", errRun.IsError, errRun.Output)
	}

	// 6. Mutual exclusion & timeout bounds
	both := p.expkitRunTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000","target":"https://demo.test","payload":"id","payload_file":"a.txt"}`))
	if !both.IsError || !strings.Contains(both.Output, "mutually exclusive") {
		t.Fatalf("expected mutual exclusion error, got: %+v", both)
	}
	badTimeout := p.expkitRunTool().Call(context.Background(), env, json.RawMessage(`{"id":"cve-2026-1000","target":"https://demo.test","timeout":999}`))
	if !badTimeout.IsError || !strings.Contains(badTimeout.Output, "timeout must be between") {
		t.Fatalf("expected timeout range error, got: %+v", badTimeout)
	}
	// 7. expkit_run schema exposes env and omits retired resource injection parameters
	var runSchema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(p.expkitRunTool().Schema, &runSchema); err != nil {
		t.Fatalf("decode run schema: %v", err)
	}
	if _, ok := runSchema.Properties["env"]; !ok {
		t.Fatalf("expkit_run schema missing env property")
	}
}

func TestExpkitPayloadStaging(t *testing.T) {
	home := t.TempDir()
	svc := expkit.NewService(expkit.Config{RuntimeDir: home, ExportHost: "127.0.0.1", Runner: &stubRunner{}}, nil, nil, expkit.Ports{})
	path, err := svc.StagePayloadFile([]byte("secret-payload"))
	if err != nil {
		t.Fatalf("StagePayloadFile: %v", err)
	}
	defer os.Remove(path)
	if !strings.HasPrefix(path, expkit.TempDir(home)+string(filepath.Separator)) {
		t.Fatalf("staged file = %q, want under %q", path, expkit.TempDir(home))
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat staged file: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o400 {
		t.Fatalf("staged file mode = %o, want 0400", perm)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != "secret-payload" {
		t.Fatalf("staged file content = %q, err = %v", string(got), err)
	}
}

func TestExpkitToolsWithPostgreSQLStores(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	writeTestRule(t, home, "onlyoffice-jwt-rce", `version: 2
id: onlyoffice-jwt-rce
name: ONLYOFFICE JWT RCE
description: Matches ONLYOFFICE title
fingerprint: 'http.body.title="ONLYOFFICE"'
entrypoint: ["python3", "/rule/exploit.py"]
target:
  type: url
  description: Target ONLYOFFICE Document Server URL
  schemes: [http, https]
env:
  JWT_SECRET: null
  JWT_ISSUER: ""
timeout: 30
`)

	var capturedEnv []string
	runner := &stubRunner{
		images: map[string]bool{"ocellus-sandbox:latest": true},
		runFn: func(_ context.Context, spec docker.RunSpec, _ func([]byte)) (docker.RunOutcome, error) {
			capturedEnv = spec.Env
			return docker.RunOutcome{ExitCode: 0}, nil
		},
	}

	h := newHarness(t, harnessOptions{home: home, runner: runner})
	p := h.p
	admin := journal.User("admin")
	suffix := time.Now().UnixNano()
	orgA, orgB := h.org(t, "ExpkitPluginA"), h.org(t, "ExpkitPluginB")

	// Create matching asset on orgA
	hostKey := fmt.Sprintf("onlyoffice-%d.test", suffix)
	obs, err := h.svc.Assets.UpsertAsset(ctx, admin, asset.AssetWrite{OrganizationID: orgA.ID, Observation: asset.Observation{
		Hostname:  hostKey,
		Port:      443,
		Protocol:  "https",
		HTTPTitle: "ONLYOFFICE Docs",
	}})
	if err != nil {
		t.Fatal(err)
	}
	resourceA, err := h.svc.Resources.Upsert(ctx, admin, resource.NewInput{
		OrganizationID: orgA.ID,
		Kind:           "other",
		Title:          "JWT Secret",
		Username:       "jwt-user",
		Password:       "TOP-SECRET-JWT-999",
		Extra:          map[string]any{"issuer": "docs"},
	})
	if err != nil {
		t.Fatal(err)
	}
	resourceB, err := h.svc.Resources.Upsert(ctx, admin, resource.NewInput{
		OrganizationID: orgB.ID,
		Kind:           "other",
		Title:          "Other Org Secret",
		Password:       "OTHER-ORG-SECRET",
	})
	if err != nil {
		t.Fatal(err)
	}
	envA := &stubToolEnv{sessionID: 1, workspaceID: orgA.ID, outputLimit: 8000}
	envB := &stubToolEnv{sessionID: 2, workspaceID: orgB.ID, outputLimit: 8000}

	// 1. expkit_search with asset matches fingerprint DSL
	searchRes := p.expkitSearchTool().Call(ctx, envA, json.RawMessage(fmt.Sprintf(`{"asset":"%d"}`, obs.Asset.ID)))
	if searchRes.IsError {
		t.Fatalf("search by asset failed: %s", searchRes.Output)
	}
	if !strings.Contains(searchRes.Output, `"onlyoffice-jwt-rce"`) {
		t.Fatalf("expected onlyoffice-jwt-rce matched for asset %d, got:\n%s", obs.Asset.ID, searchRes.Output)
	}
	// the asset is on a host of orgA only: orgB cannot match it
	if res := p.expkitSearchTool().Call(ctx, envB, json.RawMessage(fmt.Sprintf(`{"asset":"%d"}`, obs.Asset.ID))); !res.IsError {
		t.Fatalf("expkit_search matched an asset of another organization: %s", res.Output)
	}

	// 2. expkit_run passes declared env values directly into container env
	runOK := p.expkitRunTool().Call(ctx, envA, json.RawMessage(fmt.Sprintf(
		`{"id":"onlyoffice-jwt-rce","target":"https://%s","env":{"JWT_SECRET":"TOP-SECRET-JWT-999","JWT_ISSUER":"docs"}}`,
		hostKey,
	)))
	if runOK.IsError {
		t.Fatalf("run with env failed: %s", runOK.Output)
	}
	envJoined := strings.Join(capturedEnv, "\n")
	if !strings.Contains(envJoined, "JWT_SECRET=TOP-SECRET-JWT-999") || !strings.Contains(envJoined, "JWT_ISSUER=docs") {
		t.Fatalf("expected env values in container env, got: %v", capturedEnv)
	}

	// 3. resource_get returns full resource + secret for same org, records the read, and rejects cross-org access;
	// resource_search omits secrets.
	searchResourceRes := p.resourceSearchTool().Call(ctx, envA, json.RawMessage(`{}`))
	if searchResourceRes.IsError || strings.Contains(searchResourceRes.Output, "TOP-SECRET-JWT-999") {
		t.Fatalf("resource_search failed or leaked secret: %+v", searchResourceRes)
	}
	getResourceRes := p.resourceGetTool().Call(ctx, envA, json.RawMessage(fmt.Sprintf(`{"id":"%d"}`, resourceA.Resource.ID)))
	if getResourceRes.IsError || !strings.Contains(getResourceRes.Output, "TOP-SECRET-JWT-999") || !strings.Contains(getResourceRes.Output, `"username": "jwt-user"`) {
		t.Fatalf("resource_get expected metadata and secret, got: %+v", getResourceRes)
	}
	reads := h.entries(t, orgA.ID, journal.KindResource, resourceA.Resource.ID)
	if last := reads[len(reads)-1]; last.Entry.Op != journal.OpValueRead || last.Entry.Actor != journal.Session(1, 0, "") || last.Entry.Detail["via"] != "tool" {
		t.Fatalf("resource_get must record value_read by the session, got %+v", last.Entry)
	}
	crossOrgRes := p.resourceGetTool().Call(ctx, envA, json.RawMessage(fmt.Sprintf(`{"id":"%d"}`, resourceB.Resource.ID)))
	if !crossOrgRes.IsError || strings.Contains(crossOrgRes.Output, "OTHER-ORG-SECRET") {
		t.Fatalf("expected cross-org rejection without leaking secret, got: %+v", crossOrgRes)
	}
	if got := h.entries(t, orgB.ID, journal.KindResource, resourceB.Resource.ID); got[len(got)-1].Entry.Op == journal.OpValueRead {
		t.Fatalf("a refused read must not be recorded, got %+v", got[len(got)-1].Entry)
	}
}

func TestFindingAndExpkitToolSchemasExposeOWASPEnum(t *testing.T) {
	if !slices.Equal(expkit.Categories, finding.Categories) {
		t.Fatalf("expkit.Categories = %v, want %v", expkit.Categories, finding.Categories)
	}
	checkSchema := func(name string, raw json.RawMessage, wantRequiredCat bool) {
		t.Helper()
		var s struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
			Required []string `json:"required"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatalf("%s unmarshal schema: %v", name, err)
		}
		got := s.Properties["category"].Enum
		if !slices.Equal(got, finding.Categories) {
			t.Fatalf("%s category enum = %v, want %v", name, got, finding.Categories)
		}
		if slices.Contains(s.Required, "category") != wantRequiredCat {
			t.Fatalf("%s required = %v, wantRequiredCat=%v", name, s.Required, wantRequiredCat)
		}
	}
	p := New(Deps{})
	checkSchema("expkit_search", p.expkitSearchTool().Schema, false)
	checkSchema("finding_search", wsTool(rt.ToolDef{}, func(context.Context, rt.ToolEnv, int64, findingSearchIn) rt.ToolResult { return rt.ToolResult{} }).Schema, false)
	checkSchema("finding_create", wsTool(rt.ToolDef{}, func(context.Context, rt.ToolEnv, int64, findingCreateIn) rt.ToolResult { return rt.ToolResult{} }).Schema, true)
	checkSchema("finding_update", wsTool(rt.ToolDef{}, func(context.Context, rt.ToolEnv, int64, findingUpdateIn) rt.ToolResult { return rt.ToolResult{} }).Schema, false)
}

func TestExpkitLearningToolsAndExpkitAuthorRole(t *testing.T) {
	home := t.TempDir()
	runner := &stubRunner{
		images: map[string]bool{"ocellus-sandbox:latest": true},
		runFn: func(_ context.Context, _ docker.RunSpec, onChunk func([]byte)) (docker.RunOutcome, error) {
			if onChunk != nil {
				onChunk([]byte("dry-run verified\n"))
			}
			return docker.RunOutcome{ExitCode: 0}, nil
		},
	}
	h := newHarness(t, harnessOptions{home: home, runner: runner})
	p := h.p

	validDraft := expkit.ExpkitDraft{
		ID: "author-demo-check",
		ProfileYAML: `version: 2
id: author-demo-check
name: Author Demo Check
description: Verifies demo vulnerability
severity: high
category: injection
entrypoint: ["python3", "/rule/main.py"]
target:
  type: url
  description: Target URL
  schemes: [http, https]
timeout: 30
`,
		Files: []expkit.DraftFile{{Path: "main.py", Content: "print('ok')\n"}},
		Notes: "Tested against local mock",
	}
	draftJSON, err := json.Marshal(validDraft)
	if err != nil {
		t.Fatal(err)
	}

	// 1. expkit_validate works and returns digest
	authorEnv := &stubToolEnv{sessionID: 99, workspaceID: organization.AuthorWorkspaceID, outputLimit: 8000}
	valRes := p.expkitValidateTool().Call(context.Background(), authorEnv, draftJSON)
	if valRes.IsError || !strings.Contains(valRes.Output, `"valid": true`) {
		t.Fatalf("expkit_validate failed: %+v", valRes)
	}

	// 2. expkit_dry_run runs only in AuthorWorkspaceID and rejects normal org workspaces
	dryInput, _ := json.Marshal(expkitDryRunIn{Draft: validDraft, Target: "https://example.test"})
	orgEnv := &stubToolEnv{sessionID: 12, workspaceID: h.org(t, "ExpkitAuthor").ID, outputLimit: 8000}
	if res := p.expkitDryRunTool().Call(context.Background(), orgEnv, dryInput); !res.IsError || !strings.Contains(res.Output, "isolated rule authoring workspace") {
		t.Fatalf("expected dry_run rejected in org workspace, got: %+v", res)
	}
	dryRes := p.expkitDryRunTool().Call(context.Background(), authorEnv, dryInput)
	if dryRes.IsError || !strings.Contains(dryRes.Output, "verdict=vulnerable") || !strings.Contains(dryRes.Output, "dry-run verified") {
		t.Fatalf("expkit_dry_run failed in author workspace: %+v", dryRes)
	}

	// 3. AuthorWorkspaceID cannot look up organization assets via expkit_search or create intakes
	if res := p.expkitSearchTool().Call(context.Background(), authorEnv, json.RawMessage(`{"asset":"1"}`)); !res.IsError {
		t.Fatalf("expected asset lookup rejected in AuthorWorkspaceID, got: %+v", res)
	}
	if res := p.expkitIntakeCreateTool().Call(context.Background(), authorEnv, json.RawMessage(`{"expkit_rule_id":"x-1","title":"X","vulnerability":"desc"}`)); !res.IsError || !strings.Contains(res.Output, "rule authoring workspace") {
		t.Fatalf("expected expkit_intake_create rejected in AuthorWorkspaceID, got: %+v", res)
	}

	// 4. expkitAuthorRole Form.Validate callback rejects missing entrypoint and accepts valid draft
	role := expkitAuthorRole(&rt.Registrar{}, p.expkitValidateTool().Schema, h.svc.Expkit)
	if role.Form == nil || role.Form.Alone || role.Form.Key != "id" || role.Form.Validate == nil {
		t.Fatalf("unexpected expkitAuthorRole form config: %+v", role.Form)
	}
	if err := role.Form.Validate(context.Background(), draftJSON); err != nil {
		t.Fatalf("expected valid draft accepted by Form.Validate, got %v", err)
	}
	badDraft := validDraft
	badDraft.Files = []expkit.DraftFile{{Path: "other.py", Content: "print(1)\n"}}
	badJSON, _ := json.Marshal(badDraft)
	if err := role.Form.Validate(context.Background(), badJSON); err == nil {
		t.Fatal("expected missing entrypoint rejected by Form.Validate")
	}

	// 5. expkit_intake_create creates a pending intake linked to the organization and session
	ctx := context.Background()
	ruleID := fmt.Sprintf("plugin-intake-%d", time.Now().UnixNano())
	createRes := p.expkitIntakeCreateTool().Call(ctx, orgEnv, json.RawMessage(fmt.Sprintf(
		`{"expkit_rule_id":%q,"title":"Plugin intake","vulnerability":"Unauthenticated config read"}`, ruleID,
	)))
	if createRes.IsError {
		t.Fatalf("expkit_intake_create failed: %s", createRes.Output)
	}
	var createOut struct {
		Intake expkit.Intake `json:"intake"`
	}
	if err := json.Unmarshal([]byte(createRes.Output), &createOut); err != nil {
		t.Fatalf("decode create output: %v", err)
	}
	if createOut.Intake.ExpkitRuleID != ruleID || createOut.Intake.Status != expkit.IntakeStatusPending || createOut.Intake.SourceOrganizationID != orgEnv.workspaceID || createOut.Intake.SourceSessionID != 12 {
		t.Fatalf("unexpected created intake: %+v", createOut.Intake)
	}
}

// The intake cites the finding that motivated it by reference (12 or ocellus:finding:12) in the `finding` parameter.
func TestExpkitIntakeCitesAFindingByReference(t *testing.T) {
	h := newHarness(t, harnessOptions{})
	p := h.p
	org := h.org(t, "IntakeFinding")
	env := &stubToolEnv{sessionID: 21, workspaceID: org.ID, outputLimit: 8000}

	var fnd struct {
		Finding struct {
			ID int64 `json:"id"`
		} `json:"finding"`
	}
	res := call(t, p.findingCreateTool(), env, map[string]any{"title": "Unauthenticated config read", "severity": "high", "category": "other", "summary": "reads /config"})
	decode(t, "finding_create", res.Output, res.IsError, &fnd)

	schema, err := json.Marshal(p.expkitIntakeCreateTool().Schema)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(schema), `"finding"`) || strings.Contains(string(schema), "finding_id") {
		t.Fatalf("expkit_intake_create schema = %s, want a finding parameter and no finding_id", schema)
	}

	for _, ref := range []string{fmt.Sprint(fnd.Finding.ID), fmt.Sprintf("ocellus:finding:%d", fnd.Finding.ID)} {
		res := call(t, p.expkitIntakeCreateTool(), env, map[string]any{
			"expkit_rule_id": fmt.Sprintf("intake-finding-%d-%d", fnd.Finding.ID, time.Now().UnixNano()), "title": "Config read", "vulnerability": "Unauthenticated config read", "finding": ref,
		})
		var out struct {
			Intake expkit.Intake `json:"intake"`
		}
		decode(t, "expkit_intake_create finding="+ref, res.Output, res.IsError, &out)
		if out.Intake.SourceFindingID != fnd.Finding.ID {
			t.Fatalf("finding=%q linked finding %d, want %d", ref, out.Intake.SourceFindingID, fnd.Finding.ID)
		}
	}
	if res := call(t, p.expkitIntakeCreateTool(), env, map[string]any{"expkit_rule_id": "intake-finding-bad", "title": "x", "vulnerability": "y", "finding": "not-a-finding"}); !res.IsError {
		t.Fatalf("a malformed finding reference was accepted: %+v", res)
	}
}
