package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
)

func TestFingerprintLearningToolsAndAuthorRole(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOptions{})
	p := h.p
	assets := h.svc.Assets

	// 1. AuthorWorkspaceID cannot create fingerprint intakes
	authorEnv := &stubToolEnv{sessionID: 99, workspaceID: organization.AuthorWorkspaceID, outputLimit: 8000}
	if res := p.fingerprintIntakeUpsertTool().Call(ctx, authorEnv, json.RawMessage(`{"name":"X","rationale":"desc"}`)); !res.IsError || !strings.Contains(res.Output, "rule authoring workspace") {
		t.Fatalf("expected fingerprint_intake_upsert rejected in AuthorWorkspaceID, got: %+v", res)
	}

	// 2. An organization workspace creates a pending intake linked to the organization and session
	suffix := fmt.Sprintf("plug%d", time.Now().UnixNano())
	fpName := "DemoPlugin " + suffix
	fpKey := asset.NormalizeFingerprintKey(fpName)

	org := h.org(t, "FingerprintPlug")
	orgEnv := &stubToolEnv{sessionID: 12, workspaceID: org.ID, outputLimit: 8000}
	createRes := p.fingerprintIntakeUpsertTool().Call(ctx, orgEnv, json.RawMessage(fmt.Sprintf(
		`{"name":%q,"category":"framework","rationale":"Distinct header","dsl_hint":"http.header=\"X-Demo\""}`, fpName,
	)))
	if createRes.IsError {
		t.Fatalf("fingerprint_intake_upsert failed: %s", createRes.Output)
	}
	var createOut struct {
		Intake asset.FingerprintIntake `json:"intake"`
	}
	if err := json.Unmarshal([]byte(createRes.Output), &createOut); err != nil {
		t.Fatalf("decode create output: %v", err)
	}
	if createOut.Intake.FingerprintKey != fpKey || createOut.Intake.Status != asset.FingerprintIntakeStatusPending || createOut.Intake.SourceOrganizationID != org.ID || createOut.Intake.SourceSessionID != 12 {
		t.Fatalf("unexpected created intake: %+v", createOut.Intake)
	}

	// 3. fingerprint_validate validates DSL without leaking sample_assets
	validDraft := asset.FingerprintDraft{
		Name:        fpName,
		Category:    "framework",
		RuleDSL:     `http.header="X-Demo" && http.body.title="Demo"`,
		Description: "Matches Demo framework",
	}
	draftJSON, err := json.Marshal(validDraft)
	if err != nil {
		t.Fatal(err)
	}
	valRes := p.fingerprintValidateTool().Call(ctx, authorEnv, draftJSON)
	if valRes.IsError || !strings.Contains(valRes.Output, `"valid": true`) || strings.Contains(valRes.Output, `"sample_assets"`) {
		t.Fatalf("unexpected fingerprint_validate output: %+v", valRes)
	}

	// 4. fingerprintAuthorRole Form.Validate rejects invalid DSL and accepts valid draft
	role := fingerprintAuthorRole(&rt.Registrar{}, p.fingerprintValidateTool().Schema, assets)
	if role.Form == nil || role.Form.Alone || role.Form.Key != "name" || role.Form.Validate == nil {
		t.Fatalf("unexpected fingerprintAuthorRole form config: %+v", role.Form)
	}
	if err := role.Form.Validate(ctx, draftJSON); err != nil {
		t.Fatalf("expected valid draft accepted by Form.Validate, got %v", err)
	}
	badDraft := validDraft
	badDraft.RuleDSL = `unknown.field="nope"`
	badJSON, _ := json.Marshal(badDraft)
	if err := role.Form.Validate(ctx, badJSON); err == nil {
		t.Fatal("expected invalid DSL rejected by Form.Validate")
	}
}

// fingerprint_search pages like the other *_search tools: limit and offset walk the matches, total counts them all.
func TestFingerprintSearchPagesWithOffset(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOptions{})
	tag := fmt.Sprintf("pagefp%d", time.Now().UnixNano())
	for i := 1; i <= 3; i++ {
		if _, err := h.svc.Assets.CreateFingerprint(ctx, journal.User("admin"), asset.Fingerprint{
			Name: fmt.Sprintf("%s-%d", tag, i), Category: "framework", RuleDSL: fmt.Sprintf(`http.header="X-%s-%d"`, tag, i), Enabled: true,
		}); err != nil {
			t.Fatalf("create fingerprint %d: %v", i, err)
		}
	}
	env := &stubToolEnv{sessionID: 5, workspaceID: h.org(t, "FingerprintSearch").ID, outputLimit: 8000}
	var seen []string
	for offset := 0; offset < 3; offset++ {
		res := call(t, h.p.fingerprintSearchTool(), env, map[string]any{"query": tag, "limit": 1, "offset": offset})
		var page struct {
			Items []asset.Fingerprint `json:"items"`
			Total int                 `json:"total"`
		}
		decode(t, "fingerprint_search", res.Output, res.IsError, &page)
		if page.Total != 3 || len(page.Items) != 1 {
			t.Fatalf("offset %d: total=%d items=%d, want total 3 with one item", offset, page.Total, len(page.Items))
		}
		seen = append(seen, page.Items[0].Name)
	}
	if seen[0] == seen[1] || seen[1] == seen[2] || seen[0] == seen[2] {
		t.Fatalf("offsets 0..2 returned %v, want three different rules", seen)
	}
	res := call(t, h.p.fingerprintSearchTool(), env, map[string]any{"query": tag, "limit": 1, "offset": 3})
	var past struct {
		Items []asset.Fingerprint `json:"items"`
	}
	decode(t, "fingerprint_search past the end", res.Output, res.IsError, &past)
	if len(past.Items) != 0 {
		t.Fatalf("offset past the end returned %d items, want none", len(past.Items))
	}
}
