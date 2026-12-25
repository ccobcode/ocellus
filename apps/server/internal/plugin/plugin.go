// Package plugin 实现内置插件 "ocellus"，向会话暴露 ocellus__* 业务工具集。
package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/jsonschema-go/jsonschema"

	rt "github.com/ccobcode/ocellus/runtime"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
)

type Deps struct {
	*wiring.Services
	// Motive 用于写工具返回前等待 Motive 投递；为 nil 时跳过等待。
	Motive MotiveWaiter
}

type MotiveWaiter interface {
	AwaitMotive(ctx context.Context, organizationID int64, within time.Duration)
}

type Plugin struct {
	deps Deps
	// reg 缓存最近一次 Register 传入的注册器，用于查询会话所属团队与任务标签。
	reg atomic.Pointer[rt.Registrar]
}

func New(deps Deps) *Plugin { return &Plugin{deps: deps} }

// hostGetAssets 为 ocellus__host_get 单次返回的资产数上限。
const hostGetAssets = 200

func (p *Plugin) ID() string { return "ocellus" }

// actor 构造当前会话发起人，附带所属团队与任务派发标签；会话外的调用由调用方在 ctx 中写明。
func (p *Plugin) actor(ctx context.Context, env rt.ToolEnv) journal.Actor {
	sid := env.SessionID()
	if sid <= 0 {
		return journal.ActorFrom(ctx)
	}
	var team int64
	var label string
	if r := p.reg.Load(); r != nil {
		if owner, err := r.Owner(ctx, sid); err == nil && owner != nil {
			team, label = owner.TeamID, owner.Label
		}
	}
	return journal.Session(sid, team, label)
}

// settle 在写工具返回前等待本组织 Motive 投递完成（至多 hook.MotiveWait），超时不报错。
func (p *Plugin) settle(ctx context.Context, orgID int64) {
	if p.deps.Motive != nil {
		p.deps.Motive.AwaitMotive(ctx, orgID, hook.MotiveWait)
	}
}

func jsonResult(v any) rt.ToolResult {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return rt.ErrorResult("encode result: %v", err)
	}
	return rt.TextResult(string(b))
}

// keptOut 为入组织闸门拒绝原因的统一表述，与 plugins/motive/prompts/execution-contract.md 保持一致。
const keptOut = "an exclusion rule, another organization's network, a network without an owner or the local network of a host outside the organization"

const skippedNote = "References under skipped were not linked: host.notMember is an asset or host ID that is not in this organization (an ID never adds a host; give its address instead); otherwise " + keptOut + " keeps them out of the organization (reason excluded, network.foreign, network.ownerless or network.hostNotMember, in that order). The record itself is saved."

var sessionPrompt = "Ocellus domain records (hosts, assets, paths, fingerprints, resources, findings, bridges and expkit rules) live in Ocellus and are accessed through `ocellus__*` tools. A host is an IP or a domain belonging to the organization; an asset is one service on a host: an endpoint (IP:port) or a site (domain:port), identified by its asset ID. Hosts, assets, resources and findings appear in Motive's tactical graph as stub nodes `ocellus:<kind>:<id>`, and `ocellus__graph_get` walks the organization's topology around any of them (relations, paged groups of neighbours); a write tool returns the record's `graph_node_id` after waiting up to " + strconv.Itoa(int(hook.MotiveWait.Seconds())) + " seconds for the node to enter the graph (a node that is not there yet arrives shortly after), and lists under `skipped` any reference that " + keptOut + " keeps out of the organization. Network bridges (`ocellus__bridge_list`, `ocellus__bridge_get`, `ocellus__bridge_create`, `ocellus__bridge_delete`, `ocellus__bridge_test`) compose multi-hop paths into target networks (a node as the first hop, SSH resource or proxy relays at any position); inside the sandbox container, `127.0.0.1:1080` serves dual HTTP/SOCKS5 routed via the organization's default bridge (or a specific bridge via `socks5h://<bridge_name>@127.0.0.1:1080`), and `ocellus__browser_open` / `ocellus__expkit_run` accept an optional `bridge` parameter. Installed Expkit containerized PoC/exploit rules can be searched by keyword or matched asset fingerprint (`ocellus__expkit_search`), inspected (`ocellus__expkit_get`) and run synchronously (`ocellus__expkit_run`). When an assessment identifies a reusable technology fingerprint or confirms a reusable vulnerability not covered by installed rules, create an intake via `ocellus__fingerprint_intake_upsert` or `ocellus__expkit_intake_create` so a human operator can review and approve rule authoring."

func withSkipped[S any](out map[string]any, skipped []S) map[string]any {
	if len(skipped) > 0 {
		out["skipped"], out["note"] = skipped, skippedNote
	}
	return out
}

func wsTool[In any](def rt.ToolDef, fn func(ctx context.Context, env rt.ToolEnv, orgID int64, in In) rt.ToolResult) rt.ToolDef {
	return rt.TypedTool(def, func(ctx context.Context, env rt.ToolEnv, in In) rt.ToolResult {
		orgID := env.WorkspaceID()
		if orgID <= 0 {
			return rt.ErrorResult("this tool requires an active organization workspace")
		}
		return fn(ctx, env, orgID, in)
	})
}

func parseRef(raw, kind string) (int64, error) {
	s := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(raw), "#"), "ocellus:"+kind+":")
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("invalid %s id %q", kind, raw)
	}
	return id, nil
}

func aiHost(row asset.HostRow) map[string]any {
	h := map[string]any{
		"host":          row.Key,
		"kind":          row.Kind,
		"network_id":    row.NetworkID,
		"graph_node_id": hook.NodeID("host", row.ID),
		"assets":        row.Assets,
		"relations":     row.Relations,
	}
	for k, v := range map[string]string{"asn_name": row.ASNName, "country": row.Country, "os": row.OS, "cdn": row.CDN, "cdn_kind": row.CDNKind} {
		if v != "" {
			h[k] = v
		}
	}
	if row.ASN != nil {
		h["asn"] = *row.ASN
	}
	if row.Membership != nil {
		h["membership"] = map[string]any{"source": row.Membership.Source, "sources": row.Membership.Sources}
	} else {
		h["membership"] = nil
	}
	if row.Excluded {
		h["excluded"] = true
	}
	return h
}

func aiAsset(a asset.Asset) map[string]any {
	out := map[string]any{"id": a.ID, "graph_node_id": hook.NodeID("asset", a.ID), "kind": a.Kind, "label": a.Ref().Label, "status": a.Status}
	for k, v := range map[string]string{"protocol": a.Protocol, "title": a.HTTPTitle} {
		if v != "" {
			out[k] = v
		}
	}
	if len(a.Technologies) > 0 {
		out["technologies"] = a.Technologies
	}
	return out
}

// ---- Tool Input Schemas ----

type assetSearchIn struct {
	Query     string `json:"query,omitempty" jsonschema:"Boolean asset DSL or keyword query (e.g. host.port=443 && service.protocol=\"https\")"`
	Kind      string `json:"kind,omitempty" jsonschema:"Filter by kind: endpoint or site"`
	Port      int    `json:"port,omitempty" jsonschema:"Exact port filter"`
	Transport string `json:"transport,omitempty" jsonschema:"Transport filter: tcp or udp"`
	Protocol  string `json:"protocol,omitempty" jsonschema:"Protocol filter (e.g. http, https, ssh)"`
	Limit     int    `json:"limit,omitempty" jsonschema:"Maximum rows to return (default 50)"`
	Offset    int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type hostListIn struct {
	Kind   string `json:"kind,omitempty" jsonschema:"Filter by kind: ip or domain"`
	Source string `json:"source,omitempty" jsonschema:"Filter by how the host joined the organization: registered, or derived (an IP resolved from a registered domain)"`
	Query  string `json:"query,omitempty" jsonschema:"Keywords on the host; space-separated, a record matching any keyword is listed, more matches first; or a CIDR to list the hosts inside it"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum hosts to return (default 50, at most 200)"`
	Offset int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type hostGetIn struct {
	Host string `json:"host" jsonschema:"An IP address, a domain, or a host node ID (ocellus:host:<id>) of a host in this organization"`
}

type assetGetIn struct {
	Asset string `json:"asset" jsonschema:"An asset ID (12 or ocellus:asset:12), host:port (host:port/udp for a UDP endpoint) or a URL"`
}

type assetUpsertIn struct {
	Host           string `json:"host" jsonschema:"The asset's host: an IP (the asset is an endpoint IP:port) or a domain (the asset is a site domain:port)"`
	Port           int    `json:"port" jsonschema:"Port (1-65535)"`
	Transport      string `json:"transport,omitempty" jsonschema:"tcp (default) or udp; endpoints only"`
	IP             string `json:"ip,omitempty" jsonschema:"For a site: the IP that served it"`
	Protocol       string `json:"protocol,omitempty" jsonschema:"Service protocol (e.g. http, https, ssh, mysql)"`
	Security       string `json:"security,omitempty" jsonschema:"plain or tls"`
	RawBanner      string `json:"raw_banner,omitempty" jsonschema:"Service banner text"`
	HTTPStatusCode int    `json:"http_status_code,omitempty" jsonschema:"HTTP status code for a web service"`
	HTTPTitle      string `json:"http_title,omitempty" jsonschema:"HTTP page title"`
	HTTPHeaders    string `json:"http_headers,omitempty" jsonschema:"Raw HTTP response headers"`
}

type pathSearchIn struct {
	Host   string `json:"host,omitempty" jsonschema:"Exact hostname or IP filter"`
	Port   int    `json:"port,omitempty" jsonschema:"Exact port filter"`
	Method string `json:"method,omitempty" jsonschema:"HTTP method filter (e.g. GET, POST)"`
	Query  string `json:"query,omitempty" jsonschema:"Keywords on host, path, description, or remark; space-separated, a record matching any keyword is listed, more matches first"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum paths to return (default 50)"`
	Offset int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type pathGetIn struct {
	ID int64 `json:"id" jsonschema:"Path numeric ID"`
}

type pathUpsertIn struct {
	URL         string `json:"url,omitempty" jsonschema:"Full HTTP/HTTPS URL (automatically normalized into host, port, and pathname)"`
	Host        string `json:"host,omitempty" jsonschema:"Target hostname or IP when URL is not provided"`
	Port        int    `json:"port,omitempty" jsonschema:"Target port when URL is not provided"`
	Method      string `json:"method,omitempty" jsonschema:"HTTP method (default GET)"`
	Path        string `json:"path,omitempty" jsonschema:"URL pathname starting with /"`
	Description string `json:"description,omitempty" jsonschema:"Endpoint behavior, parameters, or auth notes"`
}

type fingerprintSearchIn struct {
	Query    string `json:"query,omitempty" jsonschema:"Keywords on fingerprint rule name or key; space-separated, a record matching any keyword is listed, more matches first"`
	Category string `json:"category,omitempty" jsonschema:"Filter by fingerprint category"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum rules to return (default 50)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type resourceSearchIn struct {
	Kind   string `json:"kind,omitempty" jsonschema:"Filter by kind: ssh, mysql, postgresql, redis, mongodb, aws, alibaba-cloud, tencent-cloud, s3, openai, anthropic, other"`
	Status string `json:"status,omitempty" jsonschema:"Filter by status: valid or invalid"`
	Query  string `json:"query,omitempty" jsonschema:"Keywords on title, address, username, or remark; space-separated, a record matching any keyword is listed, more matches first"`
	Limit  int    `json:"limit,omitempty" jsonschema:"Maximum items to return (default 50)"`
	Offset int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

type resourceGetIn struct {
	ID string `json:"id" jsonschema:"Resource ID (numeric string or ocellus:resource:<id>)"`
}

type resourceUpsertIn struct {
	Kind           string         `json:"kind" jsonschema:"Required resource kind: ssh, mysql, postgresql, redis, mongodb, aws, alibaba-cloud, tencent-cloud, s3, openai, anthropic, or other"`
	Title          string         `json:"title,omitempty" jsonschema:"Short human-readable label (without secret value)"`
	Summary        string         `json:"summary,omitempty" jsonschema:"Privilege scope and verification status"`
	Address        string         `json:"address,omitempty" jsonschema:"Target host, endpoint, or cloud account URL"`
	Username       string         `json:"username,omitempty" jsonschema:"Username, access key ID, or principal"`
	Password       string         `json:"password,omitempty" jsonschema:"Secret password, private key, or API secret token"`
	Extra          map[string]any `json:"extra,omitempty" jsonschema:"Additional structured attributes (passphrase and session_token are kept as secrets)"`
	Source         string         `json:"source,omitempty" jsonschema:"Where this resource was obtained"`
	Remark         string         `json:"remark,omitempty" jsonschema:"Optional note"`
	Host           string         `json:"host,omitempty" jsonschema:"The host this resource belongs to: an IP, a domain, host:port, or ocellus:host:<id> of a host already in this organization; an address joins the organization unless the organization's admission gate keeps it out (reported under skipped with the reason). Without it the host is inferred from address when it is already in the organization"`
	NetworkID      int64          `json:"network_id,omitempty" jsonschema:"Network (address space) the address lives in, by ID (1 is the public network; a host reports its network_id in ocellus__host_get). Without it the network is inferred from the host and address; a resource whose network cannot be inferred cannot be probed until it is set"`
	SourceHost     string         `json:"source_host,omitempty" jsonschema:"Optional lineage only (never used for network inference or routing): host where this resource was obtained (numeric ID or ocellus:host:<id> of a host already in this organization)"`
	SourceResource string         `json:"source_resource,omitempty" jsonschema:"Optional lineage only (never used for network inference or routing): resource from which this resource was derived (numeric ID or ocellus:resource:<id>)"`
	BasisRefs      []string       `json:"basis_refs,omitempty" jsonschema:"Log short IDs or node IDs (e.g. l1) supporting this resource"`
}

type resourceUpdateIn struct {
	ID        string         `json:"id" jsonschema:"Resource ID"`
	Kind      *string        `json:"kind,omitempty" jsonschema:"Updated kind"`
	Status    *string        `json:"status,omitempty" jsonschema:"Updated status: valid or invalid"`
	Title     *string        `json:"title,omitempty" jsonschema:"Updated title (an empty string clears it)"`
	Summary   *string        `json:"summary,omitempty" jsonschema:"Updated summary"`
	Address   *string        `json:"address,omitempty" jsonschema:"Updated address"`
	Username  *string        `json:"username,omitempty" jsonschema:"Updated username"`
	Password  *string        `json:"password,omitempty" jsonschema:"New secret value when rotating"`
	Extra     map[string]any `json:"extra,omitempty" jsonschema:"Extra attributes merged by key (a null value removes the key)"`
	Source    *string        `json:"source,omitempty" jsonschema:"Updated source"`
	Remark    *string        `json:"remark,omitempty" jsonschema:"Updated note"`
	Host      *string        `json:"host,omitempty" jsonschema:"The host this resource belongs to (as in ocellus__resource_upsert; an empty string clears it)"`
	NetworkID *int64         `json:"network_id,omitempty" jsonschema:"Network (address space) the address lives in, by ID; 0 infers it again from the host and address"`
}

func enumAny(vals []string) []any {
	out := make([]any, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

type findingSearchIn struct {
	Severity string `json:"severity,omitempty" jsonschema:"Filter by severity: critical, high, medium, low"`
	Category string `json:"category,omitempty" jsonschema:"Filter by OWASP Top 10:2025 vulnerability category"`
	Status   string `json:"status,omitempty" jsonschema:"Filter by status: one or a comma-separated list of draft, confirmed, dispatched, retesting, fixed, accepted, false_positive; open means draft, confirmed, dispatched, retesting and closed means fixed, accepted, false_positive"`
	Query    string `json:"query,omitempty" jsonschema:"Keywords on title, summary, category, or rule ID; space-separated, a record matching any keyword is listed, more matches first"`
	Limit    int    `json:"limit,omitempty" jsonschema:"Maximum findings to return (default 50)"`
	Offset   int    `json:"offset,omitempty" jsonschema:"Pagination offset"`
}

func (findingSearchIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["severity"].Enum = enumAny(finding.Severities)
	s.Properties["category"].Enum = enumAny(finding.Categories)
}

type findingGetIn struct {
	ID string `json:"id" jsonschema:"Finding ID (numeric string or ocellus:finding:<id>)"`
}

type findingCreateIn struct {
	Title            string   `json:"title" jsonschema:"Concise, specific vulnerability title"`
	Severity         string   `json:"severity" jsonschema:"Severity: critical, high, medium, or low"`
	Category         string   `json:"category" jsonschema:"OWASP Top 10:2025 vulnerability category (use 'other' only when none of the 10 standard categories apply)"`
	Summary          string   `json:"summary" jsonschema:"Executive summary of impact and root cause"`
	BodyMD           string   `json:"body_md,omitempty" jsonschema:"Full reproduction steps, request/response evidence, and remediation in Markdown"`
	Boundaries       string   `json:"boundaries,omitempty" jsonschema:"Affected versions, preconditions, or exploit boundaries"`
	DerivationReason string   `json:"derivation_reason,omitempty" jsonschema:"How the evidence proves this finding"`
	ExpkitRuleID     string   `json:"expkit_rule_id,omitempty" jsonschema:"Associated Expkit rule ID if verified by an Expkit rule"`
	BasisRefs        []string `json:"basis_refs,omitempty" jsonschema:"Graph short IDs (e.g. n1, c1) serving as evidence basis"`
	ConcludeRefs     []string `json:"conclude_refs,omitempty" jsonschema:"Hypothesis short IDs (e.g. h1) confirmed by this finding"`
	AssetRefs        []string `json:"asset_refs,omitempty" jsonschema:"Affected hosts or assets: asset IDs, host:port, URLs, domains, IPs or ocellus:host:<id>; IDs name only this organization's hosts and assets, addresses join the organization unless its admission gate keeps them out; a target left out is reported under skipped with the reason"`
}

func (findingCreateIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["severity"].Enum = enumAny(finding.Severities)
	s.Properties["category"].Enum = enumAny(finding.Categories)
}

// sessionStatuses 限制会话仅能将 draft 漏洞转为 confirmed 或 false_positive。
var sessionStatuses = []string{"confirmed", "false_positive"}

type findingUpdateIn struct {
	ID               string    `json:"id" jsonschema:"Finding ID"`
	Status           *string   `json:"status,omitempty" jsonschema:"Move a draft out of draft: confirmed or false_positive (the other states are set by an operator)"`
	Severity         *string   `json:"severity,omitempty" jsonschema:"Updated severity: critical, high, medium, or low"`
	Category         *string   `json:"category,omitempty" jsonschema:"Updated OWASP Top 10:2025 vulnerability category"`
	Title            *string   `json:"title,omitempty" jsonschema:"Updated title"`
	Summary          *string   `json:"summary,omitempty" jsonschema:"Updated summary"`
	BodyMD           *string   `json:"body_md,omitempty" jsonschema:"Updated Markdown reproduction report"`
	Boundaries       *string   `json:"boundaries,omitempty" jsonschema:"Updated boundaries"`
	DerivationReason *string   `json:"derivation_reason,omitempty" jsonschema:"Updated derivation reason"`
	ExpkitRuleID     *string   `json:"expkit_rule_id,omitempty" jsonschema:"Associated Expkit rule ID"`
	Remark           *string   `json:"remark,omitempty" jsonschema:"Optional review note (e.g. reason when marking false_positive)"`
	AssetRefs        *[]string `json:"asset_refs,omitempty" jsonschema:"Replaces the affected hosts or assets (as in ocellus__finding_create)"`
}

func (findingUpdateIn) RefineSchema(s *jsonschema.Schema) {
	s.Properties["status"].Enum = enumAny(sessionStatuses)
	s.Properties["severity"].Enum = enumAny(finding.Severities)
	s.Properties["category"].Enum = enumAny(finding.Categories)
}

func (p *Plugin) Register(r *rt.Registrar) error {
	p.reg.Store(r)
	r.AddSkills(skillsFS)
	r.SetPrompt(sessionPrompt)

	// ---- Organization ----
	r.AddTool("organization_get", p.organizationGetTool())

	// ---- Hosts, Assets, Paths & Fingerprints ----
	r.AddTool("host_list", p.hostListTool())

	hostRegister := p.hostRegisterTool()
	r.AddTool("host_register", hostRegister)

	r.AddTool("host_get", p.hostGetTool())
	r.AddTool("graph_get", p.graphGetTool())

	r.AddTool("survey_list", p.surveyListTool())
	r.AddTool("survey_get", p.surveyGetTool())
	r.AddTool("survey_cancel", p.surveyCancelTool())

	r.AddTool("asset_search", p.assetSearchTool())

	r.AddTool("asset_get", p.assetGetTool())

	r.AddTool("asset_upsert", p.assetUpsertTool())

	r.AddTool("path_search", p.pathSearchTool())

	r.AddTool("path_get", p.pathGetTool())

	r.AddTool("path_upsert", p.pathUpsertTool())

	validateFingerprint := p.registerFingerprintTools(r)

	// ---- Resources ----
	r.AddTool("resource_search", p.resourceSearchTool())
	r.AddTool("resource_get", p.resourceGetTool())
	r.AddTool("resource_upsert", p.resourceUpsertTool())
	r.AddTool("resource_update", p.resourceUpdateTool())

	// ---- Findings ----
	r.AddTool("finding_search", p.findingSearchTool())
	r.AddTool("finding_get", p.findingGetTool())
	r.AddTool("finding_create", p.findingCreateTool())
	r.AddTool("finding_update", p.findingUpdateTool())

	validateDraft := p.registerExpkitTools(r)
	p.registerBrowserTools(r)
	p.registerBridgeTools(r)
	r.AddRole(reconRole(r, hostRegister.Schema))
	r.AddRole(expkitAuthorRole(r, validateDraft.Schema, p.deps.Expkit))
	r.AddRole(fingerprintAuthorRole(r, validateFingerprint.Schema, p.deps.Assets))
	return nil
}

func (p *Plugin) organizationGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get the current organization: its name and description.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, _ struct{}) rt.ToolResult {
		o, err := p.deps.Organizations.Get(ctx, orgID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"id": o.ID, "name": o.Name, "description": o.Description, "created_at": o.CreatedAt})
	})
}

func (p *Plugin) hostListTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "List the current organization's hosts, newest first: each host with its kind, how it joined the organization (registered, or derived from a registered domain's DNS), CDN mark, relations, asset count and latest survey.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in hostListIn) rt.ToolResult {
		limit := in.Limit
		if limit <= 0 {
			limit = 50
		}
		page, err := p.deps.Assets.ListHosts(ctx, asset.HostFilter{
			OrganizationID: orgID,
			Kind:           in.Kind,
			Source:         in.Source,
			Query:          in.Query,
			Limit:          min(limit, 200),
			Offset:         in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		views, err := p.deps.HostViews(ctx, orgID, page.Items)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		items := make([]map[string]any, len(views))
		for i, v := range views {
			items[i] = aiHost(v.HostRow)
			if v.Survey != nil {
				items[i]["survey"] = v.Survey
			}
		}
		return jsonResult(map[string]any{"items": items, "total": page.Total})
	})
}

func (p *Plugin) hostGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get a host (IP or domain) of the current organization: its membership source, CDN mark, relations to other hosts (DNS a/aaaa/cname and origin), and the assets on it.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in hostGetIn) rt.ToolResult {
		key, err := p.hostKey(ctx, orgID, in.Host)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		detail, err := p.deps.Assets.GetMemberHost(ctx, key, orgID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		items, total, err := p.deps.Assets.HostAssets(ctx, detail.Host.ID, hostGetAssets)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		out := aiHost(detail.Host)
		out["relations"] = detail.Relations
		assets := make([]map[string]any, len(items))
		for i, a := range items {
			assets[i] = aiAsset(a)
		}
		out["assets"], out["asset_count"] = assets, total
		if detail.Host.Kind == asset.HostKindIP {
			served := make([]string, len(detail.Sites))
			for i, sr := range detail.Sites {
				served[i] = fmt.Sprintf("%s:%d", sr.Hostname, sr.Port)
			}
			out["sites_served"] = served
		}
		return jsonResult(out)
	})
}

func (p *Plugin) assetSearchTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Search assets (endpoints and sites) on the current organization's hosts using the boolean asset DSL or structured filters.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in assetSearchIn) rt.ToolResult {
		page, err := p.deps.Assets.SearchAssets(ctx, asset.AssetFilter{
			Query:          in.Query,
			Kind:           in.Kind,
			Port:           in.Port,
			Transport:      in.Transport,
			Protocol:       in.Protocol,
			OrganizationID: orgID,
			Limit:          in.Limit,
			Offset:         in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(page)
	})
}

func (p *Plugin) assetGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get one asset (an endpoint or a site) on a host of the current organization with its host, observation details, the IPs that served a site, and certificate/icon pivots.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in assetGetIn) rt.ToolResult {
		id, err := p.assetOf(ctx, in.Asset)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		detail, err := p.deps.Assets.GetMemberAsset(ctx, id, orgID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		out := map[string]any{
			"asset":         detail.Asset,
			"graph_node_id": hook.NodeID("asset", id),
			"host":          aiHost(detail.Host),
			"ips":           detail.IPs,
			"related":       detail.Related,
		}
		if matched := p.deps.Expkit.MatchSubject(assetDetailToSubject(detail)); len(matched) > 0 {
			out["matched_expkit_rules"] = matched
		}
		return jsonResult(out)
	})
}

func (p *Plugin) assetUpsertTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Record a verified service observation as an asset: an endpoint (IP host) or a site (domain host). A host not yet belonging to the organization joins it as registered; a host that " + keptOut + " keeps out is refused.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in assetUpsertIn) rt.ToolResult {
		key, isIP, err := asset.ParseHost(in.Host)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		obs := asset.Observation{
			Port:        in.Port,
			Transport:   in.Transport,
			Protocol:    in.Protocol,
			Security:    in.Security,
			RawBanner:   in.RawBanner,
			HTTPTitle:   in.HTTPTitle,
			HTTPHeaders: in.HTTPHeaders,
		}
		switch {
		case isIP && strings.TrimSpace(in.IP) != "":
			return rt.ErrorResult("ip names the IP that served a site; for an endpoint put the IP in host")
		case isIP:
			obs.IP = &key
		default:
			obs.Hostname = key
			if ip := strings.TrimSpace(in.IP); ip != "" {
				obs.IP = &ip
			}
		}
		if in.HTTPStatusCode > 0 {
			code := in.HTTPStatusCode
			obs.HTTPStatusCode = &code
		}
		res, err := p.deps.Assets.UpsertAsset(ctx, p.actor(ctx, env), asset.AssetWrite{OrganizationID: orgID, Observation: obs})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		out := aiAsset(res.Asset)
		out["host_graph_node_id"] = hook.NodeID("host", res.Asset.HostID)
		return jsonResult(out)
	})
}

func (p *Plugin) pathSearchTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Search discovered HTTP/API paths in the current organization workspace.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in pathSearchIn) rt.ToolResult {
		page, err := p.deps.Assets.SearchPaths(ctx, asset.PathFilter{
			OrganizationID: orgID,
			Host:           in.Host,
			Port:           in.Port,
			Method:         in.Method,
			Query:          in.Query,
			Limit:          in.Limit,
			Offset:         in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(page)
	})
}

func (p *Plugin) pathGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get a single path record of the current organization by ID.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in pathGetIn) rt.ToolResult {
		item, err := p.deps.Assets.GetPath(ctx, in.ID, orgID)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(item)
	})
}

func (p *Plugin) pathUpsertTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Register or update a discovered web/API endpoint path (normalizes URL pathname, strips query/hash).",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in pathUpsertIn) rt.ToolResult {
		item, _, err := p.deps.Assets.UpsertPath(ctx, p.actor(ctx, env), asset.PathInput{
			OrganizationID: &orgID,
			URL:            in.URL,
			Host:           in.Host,
			Port:           in.Port,
			Method:         in.Method,
			Path:           in.Path,
			Description:    in.Description,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(item)
	})
}

func (p *Plugin) resourceView(ctx context.Context, c resource.Resource) (wiring.ResourceView, error) {
	views, err := p.deps.ResourceViews(ctx, []resource.Resource{c})
	if err != nil {
		return wiring.ResourceView{}, err
	}
	return views[0], nil
}

func (p *Plugin) findingView(ctx context.Context, f finding.Finding) (wiring.FindingView, error) {
	views, err := p.deps.FindingViews(ctx, []finding.Finding{f})
	if err != nil {
		return wiring.FindingView{}, err
	}
	return views[0], nil
}

func (p *Plugin) resourceSearchTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Search resource metadata in the current organization workspace (never returns secret passwords).",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in resourceSearchIn) rt.ToolResult {
		page, err := p.deps.Resources.List(ctx, orgID, resource.Filter{
			Kind:   in.Kind,
			Status: in.Status,
			Query:  in.Query,
			Limit:  in.Limit,
			Offset: in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		views, err := p.deps.ResourceViews(ctx, page.Items)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"items": views, "total": page.Total})
	})
}

func (p *Plugin) resourceGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get full details of a resource by ID, including its secret password or private key.",
		ReadOnly:    true,
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in resourceGetIn) rt.ToolResult {
		id, err := parseRef(in.ID, "resource")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		val, err := p.deps.Resources.Reveal(ctx, p.actor(ctx, env), orgID, id, "tool")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(val)
	})
}

func (p *Plugin) resourceUpsertTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Store a discovered or provided resource by identity (kind, network, address, username and secret); its metadata (never the secret) becomes a node in the tactical graph. The same resource stored again returns the existing one with its empty fields filled in (created is false).",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in resourceUpsertIn) rt.ToolResult {
		var prov *resource.Provenance
		if strings.TrimSpace(in.SourceHost) != "" || strings.TrimSpace(in.SourceResource) != "" {
			prov = &resource.Provenance{}
			if strings.TrimSpace(in.SourceHost) != "" {
				id, err := parseRef(in.SourceHost, "host")
				if err != nil {
					return rt.ErrorResult("source_host: %v", err)
				}
				prov.HostID = id
			}
			if strings.TrimSpace(in.SourceResource) != "" {
				id, err := parseRef(in.SourceResource, "resource")
				if err != nil {
					return rt.ErrorResult("source_resource: %v", err)
				}
				prov.ResourceID = id
			}
		}
		res, err := p.deps.Resources.Upsert(ctx, p.actor(ctx, env), resource.NewInput{
			OrganizationID: orgID,
			Kind:           in.Kind,
			Title:          in.Title,
			Summary:        in.Summary,
			Address:        in.Address,
			Username:       in.Username,
			Password:       in.Password,
			Extra:          in.Extra,
			Source:         in.Source,
			Remark:         in.Remark,
			Host:           in.Host,
			NetworkID:      in.NetworkID,
			BasisRefs:      in.BasisRefs,
			Provenance:     prov,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		view, err := p.resourceView(ctx, res.Resource)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(withSkipped(map[string]any{
			"resource": view, "graph_node_id": hook.NodeID("resource", res.Resource.ID), "created": res.Created,
		}, res.Skipped))
	})
}

func (p *Plugin) resourceUpdateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Update a resource of the current organization: metadata, host, network_id, validity status (valid/invalid), or the secret when rotating. Fields left out stay unchanged; use ocellus__resource_route_set to pin or clear a reachable route override.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in resourceUpdateIn) rt.ToolResult {
		id, err := parseRef(in.ID, "resource")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		item, skipped, err := p.deps.Resources.Update(ctx, p.actor(ctx, env), orgID, id, resource.Patch{
			Kind:      in.Kind,
			Title:     in.Title,
			Summary:   in.Summary,
			Address:   in.Address,
			Username:  in.Username,
			Password:  in.Password,
			Extra:     in.Extra,
			Source:    in.Source,
			Status:    in.Status,
			Remark:    in.Remark,
			Host:      in.Host,
			NetworkID: in.NetworkID,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		view, err := p.resourceView(ctx, item)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(withSkipped(map[string]any{"resource": view, "graph_node_id": hook.NodeID("resource", item.ID)}, skipped))
	})
}

func (p *Plugin) findingSearchTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Search security findings in the current organization workspace (without the Markdown report; read it with ocellus__finding_get).",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in findingSearchIn) rt.ToolResult {
		page, err := p.deps.Findings.List(ctx, orgID, finding.Filter{
			Severity: in.Severity,
			Category: in.Category,
			Status:   in.Status,
			Query:    in.Query,
			Limit:    in.Limit,
			Offset:   in.Offset,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		for i := range page.Items {
			page.Items[i].BodyMD = ""
		}
		views, err := p.deps.FindingViews(ctx, page.Items)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(map[string]any{"items": views, "total": page.Total})
	})
}

func (p *Plugin) findingGetTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Get complete details and Markdown reproduction report of a security finding by ID.",
		ReadOnly:    true,
	}, func(ctx context.Context, _ rt.ToolEnv, orgID int64, in findingGetIn) rt.ToolResult {
		id, err := parseRef(in.ID, "finding")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		item, err := p.deps.Findings.Get(ctx, orgID, id)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		view, err := p.findingView(ctx, item)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(view)
	})
}

func (p *Plugin) findingCreateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Submit a verified security finding draft to Ocellus and link its node to evidence and hypotheses in the tactical graph; the workspace team's writer role reviews the evidence and finalizes the report.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in findingCreateIn) rt.ToolResult {
		res, err := p.deps.Findings.Create(ctx, p.actor(ctx, env), orgID, finding.NewInput{
			Title:            in.Title,
			Severity:         in.Severity,
			Category:         in.Category,
			Summary:          in.Summary,
			BodyMD:           in.BodyMD,
			Boundaries:       in.Boundaries,
			DerivationReason: in.DerivationReason,
			ExpkitRuleID:     in.ExpkitRuleID,
			AssetRefs:        in.AssetRefs,
			BasisRefs:        in.BasisRefs,
			ConcludeRefs:     in.ConcludeRefs,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		view, err := p.findingView(ctx, res.Finding)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(withSkipped(map[string]any{"finding": view, "graph_node_id": hook.NodeID("finding", res.Finding.ID)}, res.Skipped))
	})
}

func (p *Plugin) findingUpdateTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Update a security finding of the current organization: move a draft to confirmed or false_positive, or revise its severity, category, report, affected targets or rule. Fields left out stay unchanged.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in findingUpdateIn) rt.ToolResult {
		id, err := parseRef(in.ID, "finding")
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		item, skipped, err := p.deps.Findings.Update(ctx, p.actor(ctx, env), orgID, id, finding.Patch{
			Title:            in.Title,
			Severity:         in.Severity,
			Category:         in.Category,
			Summary:          in.Summary,
			BodyMD:           in.BodyMD,
			Boundaries:       in.Boundaries,
			DerivationReason: in.DerivationReason,
			ExpkitRuleID:     in.ExpkitRuleID,
			Status:           in.Status,
			Remark:           in.Remark,
			AssetRefs:        in.AssetRefs,
		})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		view, err := p.findingView(ctx, item)
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		return jsonResult(withSkipped(map[string]any{"finding": view, "graph_node_id": hook.NodeID("finding", item.ID)}, skipped))
	})
}

// hostRegisterTool 入参即 survey.RegisterItem，其 schema 同时作为侦察表单项（见 reconRole）。
func (p *Plugin) hostRegisterTool() rt.ToolDef {
	return wsTool(rt.ToolDef{
		Description: "Register a host (one IP, domain or URL) into the current organization. Ocellus then surveys a newly registered host and records the services it finds as assets on it, unless a warning says it was not surveyed. A host already registered in the organization stays unchanged; a target an exclusion rule matches is refused, except that a rule stopping only surveys lets the host in without surveying it. The result states the assets known on the host now.",
	}, func(ctx context.Context, env rt.ToolEnv, orgID int64, in survey.RegisterItem) rt.ToolResult {
		reg, err := p.deps.Surveys.Register(ctx, p.actor(ctx, env), survey.RegisterInput{OrganizationID: orgID, RegisterItem: in})
		if err != nil {
			return rt.ErrorResult("%v", err)
		}
		p.settle(ctx, orgID)
		out := map[string]any{"host": reg.Host.Key, "graph_node_id": hook.NodeID("host", reg.Host.ID), "assets": reg.Assets}
		switch {
		case reg.AlreadyRegistered:
			out["note"] = fmt.Sprintf("Already registered in this organization; %d assets are known on it.", reg.Assets)
		case reg.Survey == nil:
			out["note"] = "Registered, not surveyed: an exclusion rule stops surveys of this host (see warning)."
		case reg.Survey.Status == survey.StatusSucceeded:
			out["note"] = fmt.Sprintf("Registered. Ocellus already surveyed this host: %d assets are on it.", reg.Assets)
		default:
			out["note"] = "Registered. Its survey is queued for a node."
		}
		if reg.Warning != "" {
			out["warning"] = reg.Warning
		}
		return jsonResult(out)
	})
}

// hostKey 将节点引用 ocellus:host:<id> 解析为主机键；组织不可见的主机按不存在处理，不回显外组织主机键。
func (p *Plugin) hostKey(ctx context.Context, orgID int64, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	rest, ok := strings.CutPrefix(s, "ocellus:host:")
	if !ok {
		return s, nil
	}
	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid host node id %q", raw)
	}
	visible, err := p.deps.Assets.HostsInOrganization(ctx, orgID, []int64{id})
	if err != nil {
		return "", err
	}
	if !visible[id] {
		return "", fmt.Errorf("host %s not found", s)
	}
	h, err := p.deps.Assets.HostByID(ctx, id)
	if err != nil {
		return "", err
	}
	return h.Key, nil
}

func (p *Plugin) assetOf(ctx context.Context, raw string) (int64, error) {
	t, err := asset.ParseAssetRef(raw)
	if err != nil {
		return 0, err
	}
	a, err := p.deps.Assets.AssetAt(ctx, t)
	if err != nil {
		return 0, err
	}
	if a == nil {
		if t.ID > 0 {
			return 0, fmt.Errorf("asset %d not found", t.ID)
		}
		return 0, fmt.Errorf("no asset is known at %s:%d/%s", t.Host, t.Port, t.Transport)
	}
	return a.ID, nil
}
