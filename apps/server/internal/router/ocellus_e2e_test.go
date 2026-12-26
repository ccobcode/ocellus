package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// hasLink 报告投影条目里有没有这条关系。
func hasLink(items []motiveItem, kind, source, target string) bool {
	for _, it := range items {
		for _, l := range it.Links {
			if l.Kind == kind && l.Source == source && l.Target == target {
				return true
			}
		}
	}
	return false
}

func TestOcellusEndToEndPostgreSQLAndGraphSync(t *testing.T) {
	e := newE2E(t)
	doJSON := func(method, path string, body any, out any) int {
		t.Helper()
		return e.do(t, method, path, body, out)
	}
	// 1. Create Organization (1:1 WorkspaceID)
	orgName := fmt.Sprintf("Acme-E2E-%d", time.Now().UnixNano())
	var org organization.Organization
	if code := doJSON("POST", "/api/v1/organizations", map[string]any{
		"name":        orgName,
		"description": "*.acme.test",
	}, &org); code != http.StatusCreated {
		t.Fatalf("create org status = %d", code)
	}
	if org.WorkspaceID != org.ID {
		t.Fatalf("Organization.WorkspaceID = %d, want %d", org.WorkspaceID, org.ID)
	}

	// 2. Create Path (strips ?a=1#frag)
	var p asset.Path
	if code := doJSON("POST", "/api/v1/paths", map[string]any{
		"organization_id": org.ID,
		"url":             "https://sso.acme.test/oauth/token?client=web#top",
		"method":          "post",
		"description":     "OAuth2 token endpoint",
	}, &p); code != http.StatusCreated {
		t.Fatalf("create path status = %d", code)
	}
	if p.Host != "sso.acme.test" || p.Port != 443 || p.Method != "POST" || p.Path != "/oauth/token" {
		t.Fatalf("unexpected normalized path: %+v", p)
	}

	// 3. Create Resource (password isolated from GET /resources/{id}, returned in GET /resources/{id}/value)
	var created wiring.ResourceView
	if code := doJSON("POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "ssh",
		"title":           "Bastion Key",
		"address":         "bastion.acme.test:22",
		"username":        "ops",
		"password":        "SUPER_SECRET_PRIVATE_KEY",
	}, &created); code != http.StatusCreated {
		t.Fatalf("create resource status = %d", code)
	}
	if !created.HasSecret {
		t.Fatal("expected HasSecret = true")
	}

	var resourceSecret resource.SecretValue
	if code := doJSON("GET", fmt.Sprintf("/api/v1/resources/%d/value", created.ID), nil, &resourceSecret); code != http.StatusOK {
		t.Fatalf("get resource value status = %d", code)
	}
	if resourceSecret.Password != "SUPER_SECRET_PRIVATE_KEY" {
		t.Fatalf("unexpected secret value %q", resourceSecret.Password)
	}

	// 4. Create Finding: the affected asset is given as a URL, recorded (no survey) and its host joins the organization.
	var f wiring.FindingView
	if code := doJSON("POST", "/api/v1/findings", map[string]any{
		"organization_id": org.ID,
		"title":           "OAuth redirect_uri bypass",
		"severity":        "high",
		"category":        "authentication-failures",
		"summary":         "Arbitrary subdomain takeover leaks authorization code",
		"asset_refs":      []string{"https://sso.acme.test/oauth/token"},
	}, &f); code != http.StatusCreated {
		t.Fatalf("create finding status = %d", code)
	}
	t.Cleanup(func() { _, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = 'sso.acme.test'`) })
	if len(f.AssetIDs) != 1 || len(f.Assets) != 1 || f.Assets[0].Label != "sso.acme.test:443" || f.Assets[0].ID != f.AssetIDs[0] {
		t.Fatalf("finding assets = %v / %+v, want the site sso.acme.test:443", f.AssetIDs, f.Assets)
	}
	var hosts struct {
		Items []wiring.HostView `json:"items"`
	}
	if code := doJSON("GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d", org.ID), nil, &hosts); code != http.StatusOK ||
		len(hosts.Items) != 1 || hosts.Items[0].Key != "sso.acme.test" || hosts.Items[0].Membership.Source != asset.SourceRegistered || hosts.Items[0].Survey != nil {
		t.Fatalf("hosts = %+v, want sso.acme.test registered without a survey", hosts.Items)
	}
	// 组织、平面、主机与路径没有状态：它们只有一个取值，只有一个取值的不是状态。
	for _, list := range []string{"/api/v1/organizations", fmt.Sprintf("/api/v1/networks?organization_id=%d", org.ID),
		fmt.Sprintf("/api/v1/hosts?organization_id=%d", org.ID), fmt.Sprintf("/api/v1/paths?organization_id=%d", org.ID)} {
		var raw json.RawMessage
		if code := doJSON("GET", list, nil, &raw); code != http.StatusOK {
			t.Fatalf("GET %s = %d", list, code)
		}
		var page struct {
			Items []map[string]any `json:"items"`
		}
		if json.Unmarshal(raw, &page.Items) != nil {
			_ = json.Unmarshal(raw, &page)
		}
		if len(page.Items) == 0 {
			t.Fatalf("GET %s listed nothing: %s", list, raw)
		}
		for _, row := range page.Items {
			if _, ok := row["status"]; ok {
				t.Fatalf("GET %s row %v carries a status", list, row)
			}
		}
	}

	// 5. 每次写入在流水里留下条目（发起人是操作员），投递把它们投给 Motive：规范的节点编号，主机-资产与资产-漏洞的关系，两条信号，不带密钥。
	e.settle(t)
	for _, c := range []struct {
		kind journal.Kind
		id   int64
		op   string
	}{
		{journal.KindResource, created.ID, "created"},
		{journal.KindResource, created.ID, "value_read"},
		{journal.KindFinding, f.ID, "created"},
		{journal.KindPath, p.ID, "created"},
	} {
		got := e.entries(t, org.ID, c.kind, c.id)
		if !slices.Contains(ops(got), c.op) || got[0].Entry.Actor != journal.User("admin") {
			t.Fatalf("journal of %s %d = %v, want %s by the operator", c.kind, c.id, ops(got), c.op)
		}
	}
	assetNode, findingNode := hook.NodeID("asset", f.AssetIDs[0]), hook.NodeID("finding", f.ID)
	if want := []string{"resource.created " + hook.NodeID("resource", created.ID), "finding.created " + findingNode}; !slices.Equal(e.signals(org.ID), want) {
		t.Fatalf("Motive signals = %v, want %v", e.signals(org.ID), want)
	}
	items := e.projected(org.ID)
	if !hasLink(items, "has_asset", hook.NodeID("host", hosts.Items[0].ID), assetNode) || !hasLink(items, "asset_ref", assetNode, findingNode) {
		t.Fatalf("Motive projection %+v, want the asset under its host and referenced by the finding", items)
	}
	for _, c := range e.motive(org.ID) {
		if strings.Contains(c.Raw, "SUPER_SECRET_PRIVATE_KEY") {
			t.Fatalf("a Motive batch leaked the secret: %s", c.Raw)
		}
	}
}

// TestFindingAcceptsBareHostAssetRefs: asset_refs 同时接受带端口资产与裸主机（域名、IP、ocellus:host:<id>），
// findings.asset_ids 仅保留资产编号，图同步 Links.AssetNodeIDs 按序去重包含资产与主机节点，非法单段词回 400。
func TestFindingAcceptsBareHostAssetRefs(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "bare-host-refs")
	suffix := time.Now().UnixNano()
	webHost := fmt.Sprintf("web-%d.acme.test", suffix)
	bareHost := fmt.Sprintf("bare-%d.acme.test", suffix)
	ipHost := fmt.Sprintf("198.51.100.%d", suffix%150+101)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = ANY($1)`, []string{webHost, bareHost, ipHost})
	})

	var f wiring.FindingView
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{
		"organization_id": org.ID,
		"title":           "Mixed host and asset refs",
		"severity":        "medium",
		"category":        "broken-access-control",
		"asset_refs":      []string{"https://" + webHost + "/login", bareHost, ipHost, webHost + ":443"},
	}, &f); code != http.StatusCreated {
		t.Fatalf("create finding status = %d", code)
	}
	if len(f.AssetIDs) != 1 {
		t.Fatalf("finding asset_ids = %v, want only the 1 port-bearing asset", f.AssetIDs)
	}
	bare, err := e.svc.Assets.HostByKey(context.Background(), bareHost)
	if err != nil {
		t.Fatalf("bare host not stored: %v", err)
	}
	ip, err := e.svc.Assets.HostByKey(context.Background(), ipHost)
	if err != nil {
		t.Fatalf("ip host not stored: %v", err)
	}
	// 漏洞记下受影响的资产与裸主机（host_ids），投影里漏洞的资产引用关系连着它们。
	if !slices.Equal(f.HostIDs, []int64{bare.ID, ip.ID}) {
		t.Fatalf("finding host_ids = %v, want [%d %d]", f.HostIDs, bare.ID, ip.ID)
	}
	// 视图给只引用的主机配上名字（主机键），控制台的编辑原样回填它们。
	if len(f.Hosts) != 2 || f.Hosts[0].ID != bare.ID || f.Hosts[0].Key != bareHost || f.Hosts[1].Key != ipHost {
		t.Fatalf("finding hosts = %+v, want %s and %s", f.Hosts, bareHost, ipHost)
	}
	e.settle(t)
	findingNode := hook.NodeID("finding", f.ID)
	for _, src := range []string{hook.NodeID("asset", f.AssetIDs[0]), hook.NodeID("host", bare.ID), hook.NodeID("host", ip.ID)} {
		if !hasLink(e.projected(org.ID), "asset_ref", src, findingNode) {
			t.Fatalf("Motive projection lacks %s -asset_ref-> %s: %+v", src, findingNode, e.projected(org.ID))
		}
	}

	// ocellus:host:<id> 同样放行，未知单段短编号（如 "s1"）拒绝为 400 且不写脏主机。
	var f2 wiring.FindingView
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{
		"organization_id": org.ID,
		"title":           "Host node ID ref",
		"severity":        "low",
		"category":        "security-misconfiguration",
		"asset_refs":      []string{hook.NodeID("host", bare.ID)},
	}, &f2); code != http.StatusCreated {
		t.Fatalf("create finding with ocellus:host id status = %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{
		"organization_id": org.ID,
		"title":           "Invalid short ref",
		"severity":        "low",
		"category":        "security-misconfiguration",
		"asset_refs":      []string{"s1"},
	}, nil); code != http.StatusBadRequest {
		t.Fatalf("invalid single-label asset_ref status = %d, want 400", code)
	}
}

// TestFindingGroupsAndSummary：漏洞的状态筛选认 open 与 closed 两组，host 认 none；分组按严重度或主机
// （一项漏洞落在几台主机上就进几组，没有归属的一组垫底），汇总给出待处理的计数与涉及的主机和资产；不认得的取值是 400。
func TestFindingGroupsAndSummary(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "finding-groups")
	suffix := time.Now().UnixNano()
	web, api := fmt.Sprintf("web-%d.groups.test", suffix), fmt.Sprintf("api-%d.groups.test", suffix)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = ANY($1)`, []string{web, api})
	})
	newFinding := func(title, severity, status string, refs ...string) int64 {
		t.Helper()
		body := map[string]any{"organization_id": org.ID, "title": title, "severity": severity, "category": "injection", "asset_refs": refs}
		var f wiring.FindingView
		if code := e.do(t, "POST", "/api/v1/findings", body, &f); code != http.StatusCreated {
			t.Fatalf("create finding %q status = %d", title, code)
		}
		// An operator's finding starts confirmed; retesting is reached through dispatched.
		steps := []string{status}
		if status == "retesting" {
			steps = []string{"dispatched", "retesting"}
		}
		for _, st := range steps {
			if st == "" {
				continue
			}
			if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/findings/%d", f.ID), map[string]any{"status": st}, nil); code != http.StatusOK {
				t.Fatalf("set status of %q to %s = %d", title, st, code)
			}
		}
		return f.ID
	}
	both := newFinding("Shared session secret", "critical", "", "https://"+web+"/login", "https://"+api+"/v1")
	webOnly := newFinding("Reflected XSS", "medium", "", "https://"+web+"/search")
	unlinked := newFinding("Weak password policy", "low", "retesting")
	fixed := newFinding("Old debug endpoint", "high", "fixed", "https://"+api+"/debug")
	var fixedView wiring.FindingView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/findings/%d", fixed), nil, &fixedView); code != http.StatusOK || len(fixedView.AssetIDs) != 1 {
		t.Fatalf("get finding %d: status %d, refs %v", fixed, code, fixedView.AssetIDs)
	}
	fixedAsset := fixedView.AssetIDs[0]

	ids := func(path string) []int64 {
		t.Helper()
		var page struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
		}
		if code := e.do(t, "GET", path, nil, &page); code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, code)
		}
		out := []int64{}
		for _, it := range page.Items {
			out = append(out, it.ID)
		}
		slices.Sort(out)
		return out
	}
	sorted := func(v ...int64) []int64 { slices.Sort(v); return v }
	base := fmt.Sprintf("/api/v1/findings?organization_id=%d", org.ID)
	for path, want := range map[string][]int64{
		base + "&status=open":                                   sorted(both, webOnly, unlinked),
		base + "&status=closed":                                 {fixed},
		base + "&status=fixed,retesting":                        sorted(unlinked, fixed),
		base + "&host=" + web:                                   sorted(both, webOnly),
		base + "&host=" + api + "&status=open":                  {both},
		base + "&host=none":                                     {unlinked},
		base + "&asset_id=" + strconv.FormatInt(fixedAsset, 10): {both, fixed},
		base + "&host=" + web + "&asset_id=" + strconv.FormatInt(fixedAsset, 10): {},
		base + "&asset_id=" + strconv.FormatInt(fixedAsset, 10) + ",999999999":   {both, fixed},
		base + "&host=missing-" + web:                                            {},
		base + "&severity=critical&status=closed":                                {},
	} {
		if got := ids(path); !slices.Equal(got, want) {
			t.Errorf("GET %s = %v, want %v", path, got, want)
		}
	}

	groups := func(by string) []findingGroup {
		t.Helper()
		var res struct {
			Items []findingGroup `json:"items"`
		}
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/findings/groups?organization_id=%d&status=open&by=%s", org.ID, by), nil, &res); code != http.StatusOK {
			t.Fatalf("groups by %s status = %d", by, code)
		}
		return res.Items
	}
	keys := func(gs []findingGroup) []string {
		out := []string{}
		for _, g := range gs {
			out = append(out, fmt.Sprintf("%s:%d", g.Label, g.Total))
		}
		return out
	}
	for by, want := range map[string][]string{
		"severity":     {"critical:1", "medium:1", "low:1"},
		"host":         {web + ":2", api + ":1", "none:1"},
		"organization": {org.Name + ":3"},
	} {
		if got := keys(groups(by)); !slices.Equal(got, want) {
			t.Errorf("groups by %s = %v, want %v", by, got, want)
		}
	}

	var sum findingSummary
	if code := e.do(t, "GET", "/api/v1/findings/summary?organization_id="+strconv.FormatInt(org.ID, 10), nil, &sum); code != http.StatusOK {
		t.Fatalf("summary status = %d", code)
	}
	if sum.Total != 4 || sum.Statuses["fixed"] != 1 || sum.Open["critical"] != 1 || sum.Open["high"] != 0 ||
		sum.OpenHosts != 2 || sum.OpenAssets != 2 || sum.OpenOrganizations != 1 {
		t.Errorf("summary = %+v, want 4 findings, 1 fixed, 2 open hosts over 2 sites", sum)
	}

	for _, path := range []string{base + "&status=bogus", base + "&asset_id=1,x", "/api/v1/findings/groups?by=goal", "/api/v1/findings/groups?by=org", "/api/v1/findings/summary?status=nope"} {
		if code := e.do(t, "GET", path, nil, nil); code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", path, code)
		}
	}
}

// TestWorkbenchGroups：组织的工作台读数与分组由接口给出。主机按根域分组，IP 跟着指向它的域名，没有域名指向的 IP 一组垫底；
// 按组列出时域名在前，资产多的在前；资产可按主机筛选；资源按类型或有效性分组。
func TestWorkbenchGroups(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "workbench-groups")
	suffix := time.Now().UnixNano()
	apex := fmt.Sprintf("g%d.test", suffix)
	www, api := "www."+apex, "api."+apex
	ip, lone := fmt.Sprintf("198.51.100.%d", suffix%150+101), fmt.Sprintf("203.0.113.%d", suffix%150+101)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = ANY($1)`, []string{www, api, ip, lone})
	})
	observe := func(body map[string]any) {
		t.Helper()
		body["organization_id"] = org.ID
		if code := e.do(t, "POST", "/api/v1/assets", body, nil); code != http.StatusCreated {
			t.Fatalf("record asset %v status = %d", body, code)
		}
	}
	observe(map[string]any{"hostname": www, "port": 443})
	observe(map[string]any{"hostname": www, "port": 8443})
	observe(map[string]any{"hostname": api, "port": 443})
	observe(map[string]any{"ip": ip, "port": 22, "transport": "tcp"})
	observe(map[string]any{"ip": lone, "port": 3306, "transport": "tcp"})
	wwwHost, err := e.svc.Assets.HostByKey(ctx, www)
	if err != nil {
		t.Fatal(err)
	}
	ipHost, err := e.svc.Assets.HostByKey(ctx, ip)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Journal.InTx(ctx, func(tx *journal.Tx) error {
		return e.svc.Assets.RelateTx(ctx, tx, journal.User("admin"), "a", wwwHost.ID, ipHost.ID)
	}); err != nil {
		t.Fatal(err)
	}

	// The IPs' networks and countries, as a survey records them; the domains stay unsurveyed
	if _, err := e.db.ExecContext(ctx, `UPDATE hosts SET scanned_at = now(), asn = 64500, asn_name = 'Example Net', country = CASE key WHEN $1 THEN 'US' ELSE 'DE' END WHERE key = ANY($2)`, ip, []string{ip, lone}); err != nil {
		t.Fatal(err)
	}
	var groups struct {
		Items  []asset.HostGroup `json:"items"`
		Totals asset.HostTotals  `json:"totals"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/hosts/groups?organization_id=%d", org.ID), nil, &groups); code != http.StatusOK {
		t.Fatalf("host groups status = %d", code)
	}
	want := []asset.HostGroup{
		{Key: apex, Hosts: 3, Domains: 2, IPs: 1, Assets: 4},
		{Key: asset.ApexNone, Hosts: 1, IPs: 1, Assets: 1},
	}
	tot := groups.Totals
	if !slices.Equal(groups.Items, want) || tot.Hosts != 4 || tot.Domains != 2 || tot.IPs != 2 || tot.WithAssets != 4 || tot.Assets != 5 || tot.Unsurveyed != 2 {
		t.Errorf("host groups = %+v / %+v, want %+v", groups.Items, groups.Totals, want)
	}
	if !slices.Equal(tot.ASNs, []asset.HostFacet{{Key: "AS64500", Label: "Example Net", Hosts: 2}}) ||
		!slices.Equal(tot.Countries, []asset.HostFacet{{Key: "DE", Hosts: 1}, {Key: "US", Hosts: 1}}) {
		t.Errorf("host networks = %+v / %+v, want one ASN over both IPs and DE, US", tot.ASNs, tot.Countries)
	}
	keys := func(path string) []string {
		t.Helper()
		var page struct {
			Items []struct {
				Key string `json:"key"`
			} `json:"items"`
			Total int `json:"total"`
		}
		if code := e.do(t, "GET", path, nil, &page); code != http.StatusOK {
			t.Fatalf("GET %s status = %d", path, code)
		}
		out := []string{}
		for _, it := range page.Items {
			out = append(out, it.Key)
		}
		return out
	}
	hosts := fmt.Sprintf("/api/v1/hosts?organization_id=%d&apex=", org.ID)
	if got := keys(hosts + apex); !slices.Equal(got, []string{www, api, ip}) {
		t.Errorf("hosts under %s = %v, want domains first by assets, then the IP", apex, got)
	}
	if got := keys(hosts + apex + "&limit=1&offset=1"); !slices.Equal(got, []string{api}) {
		t.Errorf("second host under %s = %v, want [%s]", apex, got, api)
	}
	if got := keys(hosts + "none"); !slices.Equal(got, []string{lone}) {
		t.Errorf("hosts with no domain = %v, want [%s]", got, lone)
	}
	var assets struct {
		Items []asset.AssetRow `json:"items"`
	}
	if code := e.do(t, "GET", "/api/v1/assets?host="+www, nil, &assets); code != http.StatusOK || len(assets.Items) != 2 {
		t.Errorf("assets on %s: status %d, %d assets, want 2", www, code, len(assets.Items))
	}
	// 根台账的资产行带上主机的成员组织
	for _, a := range assets.Items {
		if !slices.Equal(a.Organizations, []int64{org.ID}) {
			t.Errorf("asset %d organizations = %v, want [%d]", a.ID, a.Organizations, org.ID)
		}
	}

	newResource := func(kind string, status string) {
		t.Helper()
		body := map[string]any{"organization_id": org.ID, "kind": kind, "title": kind, "username": fmt.Sprintf("u%d", time.Now().UnixNano())}
		var c wiring.ResourceView
		if code := e.do(t, "POST", "/api/v1/resources", body, &c); code != http.StatusCreated {
			t.Fatalf("create resource status = %d", code)
		}
		if status != "" {
			if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", c.ID), map[string]any{"status": status}, nil); code != http.StatusOK {
				t.Fatalf("set resource status = %d", code)
			}
		}
	}
	newResource("ssh", "")
	newResource("aws", "invalid")
	newResource("ssh", "")
	resourceGroups := func(by string) []string {
		t.Helper()
		var res struct {
			Items []resourceGroup `json:"items"`
		}
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/groups?organization_id=%d&by=%s", org.ID, by), nil, &res); code != http.StatusOK {
			t.Fatalf("resource groups by %s status = %d", by, code)
		}
		out := []string{}
		for _, g := range res.Items {
			out = append(out, fmt.Sprintf("%s:%d:%d", g.Label, g.Total, g.Statuses["valid"]))
		}
		return out
	}
	for by, want := range map[string][]string{
		"kind":   {"ssh:2:2", "aws:1:0"},
		"status": {"valid:2:2", "invalid:1:0"},
	} {
		if got := resourceGroups(by); !slices.Equal(got, want) {
			t.Errorf("resource groups by %s = %v, want %v", by, got, want)
		}
	}
	for _, path := range []string{"/api/v1/resources/groups?by=goal", "/api/v1/resources/groups?by=host"} {
		if code := e.do(t, "GET", path, nil, nil); code != http.StatusBadRequest {
			t.Errorf("GET %s status = %d, want 400", path, code)
		}
	}
}

// TestAssetWriteLeavesFingerprintsToRules：写资产的接口不收指纹标签（只由指纹规则打），也不再有产品，版本与备注（资产没有存备注的地方）。
func TestAssetWriteLeavesFingerprintsToRules(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "asset-fingerprints")
	ip := fmt.Sprintf("198.51.100.%d", time.Now().UnixNano()%150+101)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = $1`, ip)
	})
	for _, body := range []map[string]any{
		{"ip": ip, "port": 22, "technologies": []string{"Anything"}},
		{"ip": ip, "port": 22, "product": "OpenSSH", "version": "9.6"},
		{"ip": ip, "port": 22, "remark": "process:sshd"},
	} {
		body["organization_id"] = org.ID
		if code := e.do(t, "POST", "/api/v1/assets", body, nil); code != http.StatusBadRequest {
			t.Fatalf("record asset %v status = %d, want 400", body, code)
		}
	}
}
