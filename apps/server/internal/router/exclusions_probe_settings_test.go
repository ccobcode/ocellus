package router

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/wiring"
)

func TestExclusionsCloneOverrideAndEnforcementE2E(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)

	// allExclusions reads every page of a scope's exclusions (the built-in rules alone outgrow one page).
	allExclusions := func(orgID int64) []organization.Exclusion {
		t.Helper()
		var all []organization.Exclusion
		for {
			var page struct {
				Items []organization.Exclusion `json:"items"`
				Total int                      `json:"total"`
			}
			if code := e.do(t, "GET", fmt.Sprintf("/api/v1/exclusions?organization_id=%d&limit=100&offset=%d", orgID, len(all)), nil, &page); code != http.StatusOK {
				t.Fatalf("list exclusions of organization %d = %d", orgID, code)
			}
			all = append(all, page.Items...)
			if len(page.Items) == 0 || len(all) >= page.Total {
				return all
			}
		}
	}

	// 1. Seeded global legal exclusions exist (gov/mil/edu/hospital).
	haveGlobal := map[string]bool{}
	for _, item := range allExclusions(0) {
		haveGlobal[item.Pattern] = true
	}
	for _, want := range []string{"*.gov.cn", "*.edu.cn", "*.mil.cn", "*.hospital", "*.nhs.uk"} {
		if !haveGlobal[want] {
			t.Fatalf("missing seeded global exclusion %q in %+v", want, haveGlobal)
		}
	}

	// 2. Creating organizations automatically clones global exclusions.
	orgA := e.org(t, "excl-org-a")
	orgB := e.org(t, "excl-org-b")

	orgARules := allExclusions(orgA.ID)
	var eduRule *organization.Exclusion
	for i := range orgARules {
		if orgARules[i].Pattern == "*.edu.cn" {
			eduRule = &orgARules[i]
			break
		}
	}
	if eduRule == nil {
		t.Fatalf("orgA did not receive cloned *.edu.cn exclusion: total=%d", len(orgARules))
	}

	// 3. Disabling *.edu.cn in orgA allows orgA to survey *.edu.cn while orgB and global still block it.
	disabled := false
	var updatedEdu organization.Exclusion
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/exclusions/%d", eduRule.ID), map[string]any{
		"kind":     eduRule.Kind,
		"pattern":  eduRule.Pattern,
		"category": eduRule.Category,
		"reason":   "Authorized university engagement",
		"enabled":  disabled,
	}, &updatedEdu); code != http.StatusOK || updatedEdu.Enabled {
		t.Fatalf("disable orgA *.edu.cn = %d %+v", code, updatedEdu)
	}
	// The scope is not a patch field: a body naming it is refused, not silently ignored
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/exclusions/%d", eduRule.ID), map[string]any{"organization_id": orgB.ID, "reason": "moved"}, nil); code != http.StatusBadRequest {
		t.Fatalf("update with organization_id = %d, want 400", code)
	}

	var testA, testB organization.ExclusionMatchResult
	if code := e.do(t, "POST", "/api/v1/exclusions/test", map[string]any{
		"organization_id": orgA.ID,
		"target":          "https://portal.tsinghua.edu.cn:8443/login",
	}, &testA); code != http.StatusOK || testA.Excluded {
		t.Fatalf("test orgA edu.cn = %d %+v, want excluded=false", code, testA)
	}
	if code := e.do(t, "POST", "/api/v1/exclusions/test", map[string]any{
		"organization_id": orgB.ID,
		"target":          "https://portal.tsinghua.edu.cn:8443/login",
	}, &testB); code != http.StatusOK || !testB.Excluded || testB.Match == nil || testB.Match.Pattern != "*.edu.cn" {
		t.Fatalf("test orgB edu.cn = %d %+v, want excluded by *.edu.cn", code, testB)
	}

	// Survey creation blocked in orgB, allowed in orgA.
	var regB struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/surveys", map[string]any{
		"organization_id": orgB.ID,
		"items":           []map[string]any{{"target": "portal.tsinghua.edu.cn"}},
	}, &regB); code != http.StatusOK || len(regB.Items) != 1 || regB.Items[0].Error == "" {
		t.Fatalf("orgB survey on excluded domain = %d %+v, want item error", code, regB.Items)
	}
	var regA struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/surveys", map[string]any{
		"organization_id": orgA.ID,
		"items":           []map[string]any{{"target": "portal.tsinghua.edu.cn"}},
	}, &regA); code != http.StatusOK || len(regA.Items) != 1 || regA.Items[0].Error != "" {
		t.Fatalf("orgA survey after disabling *.edu.cn = %d %+v, want success", code, regA.Items)
	}

	// 4. Batch import into orgA (CIDR, IP range, domain + inline reason, duplicate, invalid) and verify node task receives IP exclusions.
	var batchRes struct {
		Items   []organization.ExclusionBatchItem `json:"items"`
		Created int                               `json:"created"`
		Skipped int                               `json:"skipped"`
		Failed  int                               `json:"failed"`
	}
	if code := e.do(t, "POST", "/api/v1/exclusions/batch", map[string]any{
		"organization_id": orgA.ID,
		"category":        "infrastructure",
		"reason":          "batch default",
		"text":            "# comment\n198.51.100.0/24 # Out of scope subnet\n203.0.113.10-203.0.113.20 # Prod gateway\n*.gov.cn\nnot valid ???\n",
	}, &batchRes); code != http.StatusOK {
		t.Fatalf("batch exclusions = %d", code)
	}
	if batchRes.Created != 2 || batchRes.Skipped != 1 || batchRes.Failed != 1 {
		t.Fatalf("unexpected batch counts: %+v", batchRes)
	}

	// Claim the orgA domain task and confirm nodeapi.Task.Exclusions carries orgA's IP exclusions.
	_, nodeToken := createNode(t, e, fmt.Sprintf("excl-node-%d", time.Now().UnixNano()))
	nc := newNodeCall(t, e, nodeToken)
	nc.heartbeat()
	var claim nodeapi.Claim
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claim); code != http.StatusOK || len(claim.Tasks) == 0 {
		t.Fatalf("claim domain task = %d tasks=%d", code, len(claim.Tasks))
	}
	foundCIDR := false
	for _, ex := range claim.Tasks[0].Exclusions {
		if ex.Kind == rule.ExclusionKindCIDR && ex.Pattern == "198.51.100.0/24" {
			foundCIDR = true
		}
	}
	if !foundCIDR {
		t.Fatalf("claimed domain task missing orgA CIDR exclusion: %+v", claim.Tasks[0].Exclusions)
	}

	// 5. Add a new global exclusion and clone missing global rules into orgA without clobbering orgA's disabled *.edu.cn.
	var newGlobal organization.Exclusion
	if code := e.do(t, "POST", "/api/v1/exclusions", map[string]any{
		"organization_id": 0,
		"pattern":         "*.bank-test-only.example",
		"category":        "custom",
		"reason":          "Global temp rule",
	}, &newGlobal); code != http.StatusCreated {
		t.Fatalf("create global exclusion = %d", code)
	}
	t.Cleanup(func() {
		_ = e.do(t, "DELETE", fmt.Sprintf("/api/v1/exclusions/%d", newGlobal.ID), nil, nil)
	})

	var cloneRes struct {
		Cloned int64 `json:"cloned"`
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/organizations/%d/exclusions/clone", orgA.ID), nil, &cloneRes); code != http.StatusOK || cloneRes.Cloned != 1 {
		t.Fatalf("clone global exclusions into orgA = %d %+v, want cloned=1", code, cloneRes)
	}
	// orgA's *.edu.cn remains disabled, while *.bank-test-only.example is now active in orgA.
	var recheckEdu, recheckBank organization.ExclusionMatchResult
	e.do(t, "POST", "/api/v1/exclusions/test", map[string]any{"organization_id": orgA.ID, "target": "a.edu.cn"}, &recheckEdu)
	e.do(t, "POST", "/api/v1/exclusions/test", map[string]any{"organization_id": orgA.ID, "target": "app.bank-test-only.example"}, &recheckBank)
	if recheckEdu.Excluded || !recheckBank.Excluded {
		t.Fatalf("after clone: edu=%+v bank=%+v", recheckEdu, recheckBank)
	}
}

func TestProbeSettingsAutoTriggerCascadeAndAutoSurveyE2E(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)

	// Restore global probe settings at cleanup so shared test DB stays clean.
	t.Cleanup(func() {
		_ = e.do(t, "PUT", "/api/v1/probe-settings", map[string]any{
			"auto_probe":        false,
			"auto_kinds":        []string{},
			"auto_survey_scope": "off",
		}, nil)
	})

	org := e.org(t, "probe-cfg-org")

	// 1. Default global + inherited org view.
	var globalCfg probe.Settings
	if code := e.do(t, "GET", "/api/v1/probe-settings", nil, &globalCfg); code != http.StatusOK {
		t.Fatalf("get global probe settings = %d", code)
	}
	if globalCfg.AutoProbe || globalCfg.AutoSurveyScope != probe.AutoSurveyOff {
		t.Fatalf("unexpected default global probe settings: %+v", globalCfg)
	}
	var orgView probe.OrganizationSettingsView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), nil, &orgView); code != http.StatusOK || !orgView.Inherited {
		t.Fatalf("get inherited org probe settings = %d %+v", code, orgView)
	}

	// Update global -> org inherits it.
	if code := e.do(t, "PUT", "/api/v1/probe-settings", map[string]any{
		"auto_probe":        true,
		"auto_kinds":        []string{"openai"},
		"auto_survey_scope": "public",
	}, &globalCfg); code != http.StatusOK || !globalCfg.AutoProbe || globalCfg.AutoSurveyScope != probe.AutoSurveyPublic {
		t.Fatalf("update global probe settings = %d %+v", code, globalCfg)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), nil, &orgView); code != http.StatusOK || !orgView.Inherited || !orgView.Effective.AutoProbe {
		t.Fatalf("org did not inherit updated global probe settings: %+v", orgView)
	}

	// Bring a public node online and bind it as this organization's default bridge so probes dispatch to the node.
	cfgNode, nodeToken := createNode(t, e, fmt.Sprintf("cfg-node-%d", time.Now().UnixNano()))
	nc := newNodeCall(t, e, nodeToken)
	nc.heartbeat()
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "cfg-node-default",
		"hops":            []map[string]any{{"kind": "node", "node_id": cfgNode.ID}},
		"is_default":      true,
	}, nil); code != http.StatusCreated {
		t.Fatalf("create org node default bridge = %d", code)
	}

	// 2. Auto-probe respects auto_kinds: openai auto-triggers, ssh does NOT.
	var openaiResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "openai",
		"address":         "https://api.openai.example",
		"password":        "sk-auto-test",
	}, &openaiResource); code != http.StatusCreated {
		t.Fatalf("create openai resource = %d", code)
	}
	e.settle(t) // the auto probe is the resource.created reaction
	var openaiProbes struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", openaiResource.ID), nil, &openaiProbes); code != http.StatusOK || openaiProbes.Total != 1 {
		t.Fatalf("expected 1 auto-triggered probe for openai resource, got %d total=%d", code, openaiProbes.Total)
	}

	sshHost, err := e.admit(org.ID, 0, "198.51.100.88")
	if err != nil {
		t.Fatal(err)
	}
	var sshResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         sshHost.ID,
		"kind":            "ssh",
		"address":         "198.51.100.88:22",
		"username":        "root",
		"password":        "ssh-pass",
	}, &sshResource); code != http.StatusCreated {
		t.Fatalf("create ssh resource = %d", code)
	}
	var sshProbes struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", sshResource.ID), nil, &sshProbes); code != http.StatusOK || sshProbes.Total != 0 {
		t.Fatalf("expected 0 auto-triggered probes for ssh resource when auto_kinds=[openai], got total=%d", sshProbes.Total)
	}

	// Excluded resource target rejected on manual trigger.
	var govResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "ssh",
		"address":         "bastion.state.gov.cn:22",
		"username":        "ops",
		"password":        "nope",
	}, &govResource); code != http.StatusCreated {
		t.Fatalf("create excluded resource = %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": govResource.ID}, nil); code != http.StatusForbidden {
		t.Fatalf("manual probe on excluded domain = %d, want 403", code)
	}

	// 3. Customize org probe settings: auto_probe=true, all types, auto_survey_scope=public.
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), map[string]any{
		"auto_probe":        true,
		"auto_kinds":        []string{},
		"auto_survey_scope": "public",
	}, &orgView); code != http.StatusOK || orgView.Inherited || !orgView.Effective.AutoProbe || len(orgView.Effective.AutoKinds) != 0 {
		t.Fatalf("save custom org probe settings = %d %+v", code, orgView)
	}

	// Trigger ssh probe manually, claim both queued probes, complete the ssh probe with:
	// - excluded host (portal.gov.cn)
	// - public host (203.0.113.45) -> should auto-survey because auto_survey_scope=public
	// - private LAN host (10.77.1.20) -> should register host only (no survey)
	// - secondary postgresql resource -> should auto-cascade a probe!
	var sshTrig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": sshResource.ID}, &sshTrig); code != http.StatusCreated {
		t.Fatalf("trigger ssh probe = %d", code)
	}
	var claimOut nodeapi.Claim
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claimOut); code != http.StatusOK || len(claimOut.Probes) < 1 {
		t.Fatalf("claim probes = %d probes=%d", code, len(claimOut.Probes))
	}
	if code, _ := nc.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", sshTrig.Probe.ID), nodeapi.ProbeResult{
		Valid:   true,
		Summary: "SSH root@198.51.100.88",
		Networks: []nodeapi.DiscoveredNetwork{
			{Key: "local"},
			{Key: "lan", CIDR: "10.77.1.0/24", LocalIP: "10.77.1.5"},
		},
		Hosts: []nodeapi.DiscoveredHost{
			{Target: "portal.gov.cn", Method: "hosts_file"},
			{Target: "203.0.113.45", Method: "ssh_config"},
			{Target: "10.77.1.20", NetworkKey: "lan", Method: "arp"},
		},
		Resources: []rule.ExtractedResource{
			{
				Kind:         "postgresql",
				Title:        "Unreachable Local PG",
				Address:      "127.0.0.1:5432",
				Username:     "postgres",
				Password:     "pg-cascade",
				SourcePath:   "/app/.env",
				SourceMethod: "process_env",
			},
			{
				Kind:         "aws",
				Title:        "Cascaded AWS Key",
				Username:     "AKIA9876543210CASC01",
				Password:     "aws-secret-cascade",
				SourcePath:   "/app/.env",
				SourceMethod: "process_env",
			},
		},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete ssh probe = %d", code)
	}
	e.settle(t) // the extracted resources' auto probes are resource.created reactions

	// Valid SSH completion extracts the local PG into the host's local plane (its route is computed through the SSH login that stands
	// on that plane, nothing is stamped on it), so BOTH the local PG resource and the public AWS key cascade probes.
	var secResources struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=postgresql", org.ID), nil, &secResources); code != http.StatusOK || len(secResources.Items) != 1 {
		t.Fatalf("expected 1 secondary pg resource, got %d %+v", code, secResources.Items)
	}
	if len(secResources.Items[0].Route) != 0 {
		t.Fatalf("extracted local PG resource is pinned to no bridge, got %+v", secResources.Items[0])
	}
	var pgProbes struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", secResources.Items[0].ID), nil, &pgProbes); code != http.StatusOK || pgProbes.Total != 1 {
		t.Fatalf("expected 1 cascaded probe for local PG via the SSH login on its host, got %d total=%d", code, pgProbes.Total)
	}
	var awsResources struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=aws", org.ID), nil, &awsResources); code != http.StatusOK || len(awsResources.Items) != 1 {
		t.Fatalf("expected 1 secondary aws resource, got %d %+v", code, awsResources.Items)
	}
	if len(awsResources.Items[0].Route) != 0 {
		t.Fatalf("public cloud API resource should not be pinned to SSH foothold bridge, got %+v", awsResources.Items[0])
	}
	var cascadedProbes struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", awsResources.Items[0].ID), nil, &cascadedProbes); code != http.StatusOK || cascadedProbes.Total != 1 {
		t.Fatalf("expected 1 cascaded probe for reachable secondary aws resource, got %d total=%d", code, cascadedProbes.Total)
	}

	// Verify discovered hosts & surveys:
	// - portal.gov.cn was excluded (neither host nor survey)
	// - 203.0.113.45 has a survey
	// - 10.77.1.20 is in org hosts, has NO survey (because scope=public)
	var orgHosts struct {
		Items []wiring.HostView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d&limit=100", org.ID), nil, &orgHosts); code != http.StatusOK {
		t.Fatalf("list org hosts = %d", code)
	}
	hostsByKey := map[string]wiring.HostView{}
	hostsByIP := map[string]wiring.HostView{}
	for _, h := range orgHosts.Items {
		hostsByKey[h.Key] = h
		if h.IP != "" {
			hostsByIP[h.IP] = h
		}
	}
	if _, ok := hostsByKey["portal.gov.cn"]; ok {
		t.Fatalf("excluded host portal.gov.cn should not be registered in org hosts")
	}
	pubHost, ok := hostsByKey["203.0.113.45"]
	if !ok || pubHost.Survey == nil {
		t.Fatalf("public host 203.0.113.45 should be registered WITH survey when auto_survey_scope=public: %+v", pubHost)
	}
	lanHost, ok := hostsByIP["10.77.1.20"]
	if !ok || lanHost.Survey != nil {
		t.Fatalf("private host 10.77.1.20 should be registered WITHOUT survey when auto_survey_scope=public: %+v", lanHost)
	}

	// 4. Reset org probe settings -> inherits global again.
	var resetView probe.OrganizationSettingsView
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), nil, &resetView); code != http.StatusOK || !resetView.Inherited || resetView.Custom != nil {
		t.Fatalf("reset org probe settings = %d %+v", code, resetView)
	}
}

func TestAutoProbeTriggersWhenReachabilityCompletedE2E(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	org := e.org(t, "auto-probe-reachability-org")

	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), map[string]any{
		"auto_probe":        true,
		"auto_kinds":        []string{"mysql"},
		"auto_survey_scope": "off",
	}, nil); code != http.StatusOK {
		t.Fatalf("save org probe settings = %d", code)
	}

	// Part 1: private-IP resource with unknown network_id -> unreachable at creation -> PATCH network_id triggers auto-probe.
	var privNet struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"name":            "reach-priv",
		"cidr":            "10.22.0.0/24",
	}, &privNet); code != http.StatusCreated {
		t.Fatalf("create private network = %d", code)
	}
	_, privToken := createNodeIn(t, e, fmt.Sprintf("reach-priv-node-%d", time.Now().UnixNano()), privNet.ID)
	privNC := newNodeCall(t, e, privToken)
	privNC.heartbeat()

	var privRes resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "mysql",
		"address":         "10.22.0.9:3306",
		"username":        "app",
		"password":        "p-priv",
	}, &privRes); code != http.StatusCreated {
		t.Fatalf("create unreachable private mysql resource = %d", code)
	}
	e.settle(t)
	var list struct {
		Total int           `json:"total"`
		Items []probe.Probe `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", privRes.ID), nil, &list); code != http.StatusOK || list.Total != 0 {
		t.Fatalf("expected 0 probes before network_id is supplied, got %d total=%d", code, list.Total)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", privRes.ID), map[string]any{
		"network_id": privNet.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("update network_id = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", privRes.ID), nil, &list); code != http.StatusOK || list.Total != 1 {
		t.Fatalf("expected 1 auto probe after supplying network_id, got %d total=%d", code, list.Total)
	}

	// Part 2: public resource blocked by a disabled default bridge -> pinning a route triggers auto-probe once;
	// after verification, route edits do not re-trigger, while secret update does.
	pubNode, pubToken := createNode(t, e, fmt.Sprintf("reach-pub-node-%d", time.Now().UnixNano()))
	pubNC := newNodeCall(t, e, pubToken)
	pubNC.heartbeat()
	var br struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "reach-disabled-default",
		"hops":            []map[string]any{{"kind": "node", "node_id": pubNode.ID}},
		"is_default":      true,
	}, &br); code != http.StatusCreated {
		t.Fatalf("create default bridge = %d", code)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", br.ID), map[string]any{"enabled": false}, nil); code != http.StatusOK {
		t.Fatalf("disable default bridge = %d", code)
	}

	var res resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "mysql",
		"address":         "203.0.113.99:3306",
		"username":        "app",
		"password":        "p1",
	}, &res); code != http.StatusCreated {
		t.Fatalf("create blocked public mysql resource = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", res.ID), nil, &list); code != http.StatusOK || list.Total != 0 {
		t.Fatalf("expected 0 probes while default bridge is disabled, got %d total=%d", code, list.Total)
	}

	// Pinning a reachable route on an unverified resource triggers auto-probe.
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", res.ID), map[string]any{
		"route": []map[string]any{{"kind": "node", "node_id": pubNode.ID}},
	}, nil); code != http.StatusOK {
		t.Fatalf("pin route on mysql resource = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", res.ID), nil, &list); code != http.StatusOK || list.Total != 1 {
		t.Fatalf("expected 1 auto probe after pinning route, got %d total=%d", code, list.Total)
	}

	// Claim and complete that probe so the resource is now verified.
	pID := list.Items[0].ID
	var claimOut nodeapi.Claim
	if code, _ := pubNC.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: pubNC.hello, Free: 4}, &claimOut); code != http.StatusOK {
		t.Fatalf("claim probes = %d", code)
	}
	claimed := false
	for _, p := range claimOut.Probes {
		if p.ID == pID {
			claimed = true
		}
	}
	if !claimed {
		t.Fatalf("expected auto probe %d to be claimed, got %+v", pID, claimOut.Probes)
	}
	if code, _ := pubNC.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", pID), nodeapi.ProbeResult{Valid: true, Summary: "mysql ok"}, nil); code != http.StatusOK {
		t.Fatalf("complete auto probe = %d", code)
	}
	e.settle(t)

	// Changing the route or clearing it after verification must NOT re-trigger auto-probe.
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/resources/%d/route", res.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("clear route = %d", code)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", res.ID), map[string]any{
		"route": []map[string]any{{"kind": "node", "node_id": pubNode.ID}},
	}, nil); code != http.StatusOK {
		t.Fatalf("re-pin route = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", res.ID), nil, &list); code != http.StatusOK || list.Total != 1 {
		t.Fatalf("expected still 1 probe after route edit on verified resource, got %d total=%d items=%+v", code, list.Total, list.Items)
	}

	// Updating the secret STILL triggers a fresh auto-probe even after verification.
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", res.ID), map[string]any{
		"password": "p2",
	}, nil); code != http.StatusOK {
		t.Fatalf("update secret = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", res.ID), nil, &list); code != http.StatusOK || list.Total != 2 {
		t.Fatalf("expected 2 probes after secret update, got %d total=%d", code, list.Total)
	}
}
