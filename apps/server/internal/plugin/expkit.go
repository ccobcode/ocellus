package plugin

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	maxExpkitRunTimeoutSec = 600
	maxPayloadFileBytes    = 10 << 20 // 10 MiB, 与工作空间文件上限一致
)

type expkitSearchIn struct {
	Query    string `json:"query,omitempty" jsonschema:"Keywords on rule ID, name, description, category, tags, or fingerprint; space-separated, a record matching any keyword is listed, more matches first"`
	Asset    string `json:"asset,omitempty" jsonschema:"Asset ID (e.g. 12 or ocellus:asset:12), host:port, or URL to match against rule fingerprint DSLs"`
	Scheme   string `json:"scheme,omitempty" jsonschema:"Filter by target URL scheme (e.g. http, https, openwire, ajp)"`
	Category string `json:"category,omitempty" jsonschema:"Filter by OWASP Top 10:2025 vulnerability category"`
	Severity string `json:"severity,omitempty" jsonschema:"Filter by severity: critical, high, medium, low"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum rules to return (default 50)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

func (expkitSearchIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["category"].Enum = enumAny(finding.Categories)
	s.Properties["severity"].Enum = enumAny(finding.Severities)
}

type expkitGetIn struct {
	ID string `json:"id" jsonschema:"Expkit rule ID from ocellus__expkit_search"`
}

type expkitRunIn struct {
	ID          string            `json:"id" jsonschema:"Expkit rule ID from ocellus__expkit_search"`
	Target      string            `json:"target" jsonschema:"Absolute target URL with hostname matching the rule's target.schemes"`
	Bridge      string            `json:"bridge,omitempty" jsonschema:"Optional bridge name in this organization to route rule container traffic through (defaults to the organization's default bridge)"`
	Payload     *string           `json:"payload,omitempty" jsonschema:"Optional text or JSON payload string (mutually exclusive with payload_file)"`
	PayloadFile string            `json:"payload_file,omitempty" jsonschema:"Optional file path inside the current workspace mounted read-only as /payload (mutually exclusive with payload)"`
	Env         map[string]string `json:"env,omitempty" jsonschema:"Optional environment variables declared by the rule profile"`
	Timeout     int               `json:"timeout,omitempty" jsonschema:"Optional execution timeout in seconds (1-600; defaults to the rule profile timeout)"`
}

type expkitIntakeCreateIn struct {
	ExpkitRuleID    string   `json:"expkit_rule_id" jsonschema:"Lowercase alphanumeric hyphen-separated ID for the new Expkit rule (e.g. cve-2026-1234 or spring-actuator-env, max 64 chars)"`
	Title           string   `json:"title" jsonschema:"Concise human-readable title of the new rule"`
	Vulnerability   string   `json:"vulnerability" jsonschema:"Technical vulnerability mechanism, affected product/versions, and detection/exploitation criteria"`
	Rationale       string   `json:"rationale,omitempty" jsonschema:"Why this vulnerability deserves a reusable Expkit rule and how it differs from existing rules"`
	FingerprintHint string   `json:"fingerprint_hint,omitempty" jsonschema:"Suggested Ocellus boolean asset DSL fingerprint (e.g. http.body.title=\"Demo\" && http.header=\"X-Powered-By\")"`
	ReproductionMD  string   `json:"reproduction_md,omitempty" jsonschema:"Sanitized Markdown reproduction steps, HTTP requests/responses, and verification evidence (never include customer secrets)"`
	TargetHint      string   `json:"target_hint,omitempty" jsonschema:"Optional target URL or service format hint for validation"`
	FindingID       string   `json:"finding_id,omitempty" jsonschema:"Optional finding ID (e.g. 12 or ocellus:finding:12) in this organization that motivated the intake"`
	AssetRefs       []string `json:"asset_refs,omitempty" jsonschema:"Optional affected asset references (asset IDs, host:port, or URLs) for traceability"`
}

type expkitDryRunIn struct {
	Draft   expkit.ExpkitDraft `json:"draft" jsonschema:"Complete rule draft snapshot (id, profile_yaml, files) to execute inside an ephemeral isolated container"`
	Target  string             `json:"target" jsonschema:"Absolute target URL with hostname matching the draft's target.schemes"`
	Payload *string            `json:"payload,omitempty" jsonschema:"Optional text or JSON payload string"`
	Env     map[string]string  `json:"env,omitempty" jsonschema:"Optional environment variables declared by the draft profile"`
	Timeout int                `json:"timeout,omitempty" jsonschema:"Optional execution timeout in seconds (1-600; defaults to the draft profile timeout)"`
}

func (p *Plugin) registerExpkitTools(r *rt.Registrar) rt.ToolDef {
	r.AddTool("expkit_search", p.expkitSearchTool())
	r.AddTool("expkit_get", p.expkitGetTool())
	r.AddTool("expkit_run", p.expkitRunTool())
	r.MarkBase("expkit_run")
	r.AddTool("expkit_intake_create", p.expkitIntakeCreateTool())
	r.MarkBase("expkit_intake_create")

	// expkit_validate 与 expkit_dry_run 仅显式授予 ocellus:expkit-author 表单 Role (不标 ReadOnly 或 MarkBase).
	validateTool := p.expkitValidateTool()
	r.AddTool("expkit_validate", validateTool)
	r.AddTool("expkit_dry_run", p.expkitDryRunTool())
	return validateTool
}

func (p *Plugin) expkitSearchTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Search installed Expkit containerized PoC/exploit rules by keyword, asset fingerprint match, target scheme, category or severity. Pass asset to find rules whose fingerprint DSL matches a known organization asset.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in expkitSearchIn) rt.ToolResult {
		filter := expkit.SearchFilter{
			Query:    in.Query,
			Scheme:   in.Scheme,
			Category: in.Category,
			Severity: in.Severity,
			Limit:    in.Limit,
			Offset:   in.Offset,
		}
		if raw := strings.TrimSpace(in.Asset); raw != "" {
			id, err := p.assetOf(ctx, raw)
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			detail, err := p.deps.Assets.GetMemberAsset(ctx, id, orgID)
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			filter.Subject = assetDetailToSubject(detail)
		}
		page, err := p.deps.Expkit.Search(ctx, filter)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(page)
	})
}

func (p *Plugin) expkitGetTool() rt.ToolDef {
	return rt.TypedTool(rt.ToolDef{
		Description: "Get the complete profile specification of an Expkit rule, including fingerprint DSL, target schemes, payload schema, declared env variables, OOB ports, timeout and local image readiness.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, in expkitGetIn) rt.ToolResult {
		detail, err := p.deps.Expkit.Get(ctx, in.ID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(detail)
	})
}

func (p *Plugin) expkitRunTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Synchronously execute an installed Expkit containerized rule against a single target with live streamed output. Inspect the rule with ocellus__expkit_get first to verify required env variables, target schemes and payload schema.",
		Timeout:     maxExpkitRunTimeoutSec * time.Second,
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in expkitRunIn) rt.ToolResult {
		if in.Timeout < 0 || in.Timeout > maxExpkitRunTimeoutSec {
			return rt.ErrorResult("timeout must be between 1 and %d seconds", maxExpkitRunTimeoutSec)
		}
		if in.Payload != nil && strings.TrimSpace(in.PayloadFile) != "" {
			return rt.ErrorResult("payload and payload_file are mutually exclusive")
		}

		var tempPayloadPath string
		if rel := strings.TrimSpace(in.PayloadFile); rel != "" {
			ws := env.Workspace()
			if ws == nil || ws.Files() == nil {
				return rt.ErrorResult("the current workspace has no accessible file system for payload_file")
			}
			data, err := ws.Files().ReadBytes(rel, maxPayloadFileBytes)
			if err != nil {
				return rt.ErrorResult("read workspace payload_file %q: %v", rel, err)
			}
			staged, err := p.deps.Expkit.StagePayloadFile(data)
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			tempPayloadPath = staged
			defer os.Remove(tempPayloadPath)
		}

		res, err := p.deps.Expkit.Run(ctx, p.actor(ctx, env), orgID, expkit.RunRequest{
			RuleID:      in.ID,
			Target:      in.Target,
			Bridge:      in.Bridge,
			Payload:     in.Payload,
			PayloadFile: tempPayloadPath,
			Env:         in.Env,
			Timeout:     in.Timeout,
		}, func(tail string) {
			env.PublishOutput(ctx, tail)
		})

		header := fmt.Sprintf("verdict=%s exit_code=%d duration_ms=%d", res.Verdict, res.ExitCode, res.DurationMS)
		budget := env.OutputLimit()
		if budget <= 0 {
			budget = 30_000
		}
		if err != nil {
			if res.Verdict == "" {
				return rt.ErrorResult("%v", err)
			}
			body := clipRunes(strings.TrimSpace(res.Output), max(512, budget-len(header)-len(err.Error())-32))
			if body != "" {
				return rt.ErrorResult("%s\nerror=%v\n%s", header, err, body)
			}
			return rt.ErrorResult("%s\nerror=%v", header, err)
		}

		body := clipRunes(strings.TrimRight(res.Output, "\n"), max(512, budget-len(header)-16))
		text := header
		if body != "" {
			text += "\n" + body
		}
		if res.Verdict == "error" {
			return rt.ErrorResult("%s", text)
		}
		return rt.TextResult(text)
	})
}

func (p *Plugin) expkitIntakeCreateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Create an Expkit rule intake for human review when a reusable vulnerability is not covered by installed rules. Never include customer secrets or private keys; a human operator approves rule authoring and final installation.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in expkitIntakeCreateIn) rt.ToolResult {
		var findingID int64
		if raw := strings.TrimSpace(in.FindingID); raw != "" {
			fid, err := parseRef(raw, "finding")
			if err != nil {
				return rt.ErrorResult("%v", err)
			}
			findingID = fid
		}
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
		intake, err := p.deps.Expkit.CreateIntake(ctx, p.actor(ctx, env), orgID, expkit.CreateIntakeInput{
			ExpkitRuleID:    in.ExpkitRuleID,
			Title:           in.Title,
			Rationale:       in.Rationale,
			Vulnerability:   in.Vulnerability,
			FingerprintHint: in.FingerprintHint,
			ReproductionMD:  in.ReproductionMD,
			TargetHint:      in.TargetHint,
			SourceFindingID: findingID,
			SourceAssetIDs:  assetIDs,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		out := map[string]any{"intake": intake}
		if p.deps.Expkit.HasRule(intake.ExpkitRuleID) {
			out["existing_rule"] = true
			out["note"] = fmt.Sprintf("Rule %q already exists in the catalog; the reviewer either overwrites it at installation or rejects the intake so it is resubmitted under another rule ID.", intake.ExpkitRuleID)
		}
		return jsonResult(out)
	})
}

func (p *Plugin) expkitValidateTool() rt.ToolDef {
	return rt.TypedTool(rt.ToolDef{
		Description: "Validate an Expkit rule draft snapshot against profile schema v2, fingerprint DSL, entrypoint script presence, collision checks, and static secret/safety warnings.",
	}, func(ctx context.Context, _ rt.ToolEnv, in expkit.ExpkitDraft) rt.ToolResult {
		val, err := p.deps.Expkit.ValidateDraft(ctx, in)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(val)
	})
}

func (p *Plugin) expkitDryRunTool() rt.ToolDef {
	return rt.TypedTool(rt.ToolDef{
		Description: "Dry-run an Expkit rule draft inside an ephemeral read-only container with the same isolation as an installed rule, without installing it. Only available inside the isolated rule authoring workspace.",
		Timeout:     maxExpkitRunTimeoutSec * time.Second,
	}, func(ctx context.Context, env rt.ToolEnv, in expkitDryRunIn) rt.ToolResult {
		if env.WorkspaceID() != organization.AuthorWorkspaceID {
			return rt.ErrorResult("expkit_dry_run is only available inside the isolated rule authoring workspace")
		}
		if in.Timeout < 0 || in.Timeout > maxExpkitRunTimeoutSec {
			return rt.ErrorResult("timeout must be between 1 and %d seconds", maxExpkitRunTimeoutSec)
		}
		res, err := p.deps.Expkit.DryRun(ctx, p.actor(ctx, env), organization.AuthorWorkspaceID, in.Draft, expkit.RunRequest{
			RuleID:  in.Draft.ID,
			Target:  in.Target,
			Payload: in.Payload,
			Env:     in.Env,
			Timeout: in.Timeout,
		}, func(tail string) {
			env.PublishOutput(ctx, tail)
		})

		header := fmt.Sprintf("verdict=%s exit_code=%d duration_ms=%d", res.Verdict, res.ExitCode, res.DurationMS)
		budget := env.OutputLimit()
		if budget <= 0 {
			budget = 30_000
		}
		if err != nil {
			if res.Verdict == "" {
				return rt.ErrorResult("%v", err)
			}
			body := clipRunes(strings.TrimSpace(res.Output), max(512, budget-len(header)-len(err.Error())-32))
			if body != "" {
				return rt.ErrorResult("%s\nerror=%v\n%s", header, err, body)
			}
			return rt.ErrorResult("%s\nerror=%v", header, err)
		}

		body := clipRunes(strings.TrimRight(res.Output, "\n"), max(512, budget-len(header)-16))
		text := header
		if body != "" {
			text += "\n" + body
		}
		if res.Verdict == "error" {
			return rt.ErrorResult("%s", text)
		}
		return rt.TextResult(text)
	})
}

func assetDetailToSubject(detail *asset.AssetDetail) *rule.Subject {
	if detail == nil {
		return nil
	}
	a := detail.Asset
	sub := &rule.Subject{
		Kind:           a.Kind,
		NetworkID:      a.NetworkID,
		NetworkKey:     a.NetworkKey,
		IP:             a.IP,
		Hostname:       a.Hostname,
		Port:           a.Port,
		Transport:      a.Transport,
		Protocol:       a.Protocol,
		Security:       a.Security,
		Status:         a.Status,
		RawBanner:      a.RawBanner,
		BannerSHA256:   a.BannerSHA256,
		HTTPStatusCode: a.HTTPStatusCode,
		HTTPTitle:      a.HTTPTitle,
		HTTPHeaders:    a.HTTPHeaders,
		HeadersSHA256:  a.HeadersSHA256,
		HTTPBody:       a.HTTPBody,
		BodySHA256:     a.BodySHA256,
		IconHash:       a.IconHash,
		IconMD5:        a.IconMD5,
		IconSHA256:     a.IconSHA256,
		TLSVersion:     a.TLSVersion,
		TLSCipher:      a.TLSCipher,
		Technologies:   a.Technologies,
		Country:        detail.Host.Country,
		ASN:            detail.Host.ASN,
		ASNName:        detail.Host.ASNName,
		OS:             detail.Host.OS,
		LastSeenAt:     a.LastSeenAt,
	}
	if a.Certificate != nil {
		sub.CertificateSHA256 = a.Certificate.SHA256
		sub.CertificateSubject = a.Certificate.Subject
		sub.CertificateIssuer = a.Certificate.Issuer
		sub.CertificateSerial = a.Certificate.Serial
		sub.CertificateSANs = a.Certificate.SANs
	}
	return sub
}

func clipRunes(s string, limit int) string {
	if limit <= 0 || utf8.RuneCountInString(s) <= limit {
		return s
	}
	r := []rune(s)
	return string(r[:limit]) + "\n... (output clipped)"
}
