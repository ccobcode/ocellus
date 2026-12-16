package plugin

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/jsonschema-go/jsonschema"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
)

type fingerprintIntakeUpsertIn struct {
	Name       string   `json:"name" jsonschema:"Unique human-readable fingerprint technology tag name for the new rule (1-64 chars, e.g. Apache Tomcat or Spring Boot)"`
	Category   string   `json:"category,omitempty" jsonschema:"Component category: protocol, service, server, database, network, middleware, framework, cms, devops, app, or other"`
	Rationale  string   `json:"rationale" jsonschema:"Why this component deserves a reusable fingerprint rule and how it differs from installed fingerprints"`
	EvidenceMD string   `json:"evidence_md,omitempty" jsonschema:"Sanitized HTTP headers, HTML title/body excerpts, protocol banners, or TLS certificate attributes (never include customer secrets or internal IPs)"`
	DSLHint    string   `json:"dsl_hint,omitempty" jsonschema:"Suggested Ocellus boolean asset DSL expression (e.g. http.header=\"X-Demo\" && http.body.title=\"Demo\")"`
	AssetRefs  []string `json:"asset_refs,omitempty" jsonschema:"Optional matched asset references (asset IDs, host:port, or URLs) for traceability"`
}

func (fingerprintIntakeUpsertIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["category"].Enum = enumAny(asset.FingerprintCategories)
}

type fingerprintValidateIn struct {
	Name        string `json:"name" jsonschema:"Unique human-readable fingerprint technology tag name (1-64 chars, e.g. Apache Tomcat)"`
	Category    string `json:"category" jsonschema:"Component category: protocol, service, server, database, network, middleware, framework, cms, devops, app, or other"`
	RuleDSL     string `json:"rule_dsl" jsonschema:"Ocellus boolean asset DSL expression matching this component"`
	Description string `json:"description,omitempty" jsonschema:"Concise technical rationale explaining what signals this fingerprint matches"`
	Enabled     *bool  `json:"enabled,omitempty" jsonschema:"Whether the rule is active upon installation (defaults to true)"`
	Notes       string `json:"notes,omitempty" jsonschema:"Author verification notes: signal selection, false-positive analysis, and edge cases checked"`
}

func (fingerprintValidateIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["category"].Enum = enumAny(asset.FingerprintCategories)
}

func (p *Plugin) registerFingerprintTools(r *rt.Registrar) rt.ToolDef {
	r.AddTool("fingerprint_search", p.fingerprintSearchTool())

	r.AddTool("fingerprint_intake_upsert", p.fingerprintIntakeUpsertTool())
	r.MarkBase("fingerprint_intake_upsert")

	// fingerprint_validate 仅显式授予 ocellus:fingerprint-author 表单 Role (不标 ReadOnly 或 MarkBase).
	validateTool := p.fingerprintValidateTool()
	r.AddTool("fingerprint_validate", validateTool)
	return validateTool
}

func (p *Plugin) fingerprintSearchTool() rt.ToolDef {
	return rt.TypedTool(rt.ToolDef{
		Description: "Search the installed asset fingerprint rules (boolean asset DSL) by keyword or category.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, in fingerprintSearchIn) rt.ToolResult {
		page, err := p.deps.Assets.ListFingerprints(ctx, asset.FingerprintFilter{
			Query:    in.Query,
			Category: in.Category,
			Limit:    in.Limit,
			Offset:   in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(page)
	})
}

func (p *Plugin) fingerprintIntakeUpsertTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Submit a fingerprint rule intake for human review when a reusable technology or product is not covered by installed fingerprints; submitting the same component again in the same session returns the pending intake instead of a new one. Never include customer secrets, private keys, or internal hostnames; a human operator approves authoring and final installation.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in fingerprintIntakeUpsertIn) rt.ToolResult {
		var assetIDs []int64
		for _, raw := range in.AssetRefs {
			if strings.TrimSpace(raw) == "" {
				continue
			}
			aid, err := p.assetOf(ctx, raw)
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			assetIDs = append(assetIDs, aid)
		}
		intake, _, err := p.deps.Assets.UpsertFingerprintIntake(ctx, p.actor(ctx, env), asset.UpsertFingerprintIntakeInput{
			Name:                 in.Name,
			Category:             in.Category,
			Rationale:            in.Rationale,
			EvidenceMD:           in.EvidenceMD,
			DSLHint:              in.DSLHint,
			SourceOrganizationID: orgID,
			SourceAssetIDs:       assetIDs,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		out := map[string]any{"intake": intake}
		if existing, cerr := p.deps.Assets.FingerprintConflict(ctx, intake.FingerprintKey, intake.Name); cerr == nil && existing != nil {
			out["existing_rule"] = existing
			out["note"] = fmt.Sprintf("Fingerprint %q already exists; the reviewer either overwrites it at installation or rejects the intake so it is resubmitted under another name.", existing.Name)
		}
		return jsonResult(out)
	})
}

func (p *Plugin) fingerprintValidateTool() rt.ToolDef {
	return rt.TypedTool(rt.ToolDef{
		Description: "Validate a fingerprint rule draft snapshot against Ocellus boolean asset DSL syntax, category constraints, duplicate name/key conflicts, and static false-positive/hygiene warnings.",
	}, func(ctx context.Context, _ rt.ToolEnv, in fingerprintValidateIn) rt.ToolResult {
		val, err := p.deps.Assets.ValidateFingerprintDraft(ctx, asset.FingerprintDraft{
			Name:        in.Name,
			Category:    in.Category,
			RuleDSL:     in.RuleDSL,
			Description: in.Description,
			Enabled:     in.Enabled,
			Notes:       in.Notes,
		}, false)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(val)
	})
}
