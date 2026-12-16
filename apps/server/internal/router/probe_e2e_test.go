package router

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/nodeexec"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func TestNetworksProbeRulesAndRealNodeProbeE2E(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	org := e.org(t, "probe-e2e")

	// 1. Networks CRUD + Merge
	var corpNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("corp-%d", time.Now().UnixNano()),
		"name":            "Corp Intranet",
		"cidr":            "10.20.0.0/16",
	}, &corpNet); code != http.StatusCreated {
		t.Fatalf("create network status = %d", code)
	}
	var branchNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("branch-%d", time.Now().UnixNano()),
		"name":            "Branch LAN",
	}, &branchNet); code != http.StatusCreated {
		t.Fatalf("create branch network status = %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": branchNet.ID,
		"target_network_id": corpNet.ID,
	}, &corpNet); code != http.StatusOK {
		t.Fatalf("merge networks status = %d", code)
	}

	// 2. Probe Rules list + create + delete
	var rulesPage struct {
		Items []probe.Rule `json:"items"`
		Total int          `json:"total"`
	}
	if code := e.do(t, "GET", "/api/v1/probe-rules", nil, &rulesPage); code != http.StatusOK || rulesPage.Total < 15 {
		t.Fatalf("list probe rules = %d total=%d, want seeded defaults", code, rulesPage.Total)
	}
	var createdRule probe.Rule
	if code := e.do(t, "POST", "/api/v1/probe-rules", map[string]any{
		"name":     fmt.Sprintf("Custom DB Table %d", time.Now().UnixNano()%100000),
		"kind":     "db_table",
		"category": "database",
		"pattern":  "%audit_tokens%",
	}, &createdRule); code != http.StatusCreated {
		t.Fatalf("create probe rule = %d", code)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/probe-rules/%d", createdRule.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete probe rule = %d", code)
	}

	// 3. Unreachable private resource rejected with 400 when no node or SSH bridge exists
	privHost, err := e.admit(org.ID, corpNet.ID, "10.20.1.50")
	if err != nil {
		t.Fatal(err)
	}
	var privResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         privHost.ID,
		"kind":            "redis",
		"address":         "10.20.1.50:6379",
		"password":        "redis-secret",
	}, &privResource); code != http.StatusCreated {
		t.Fatalf("create private resource = %d", code)
	}
	var preview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", privResource.ID), nil, &preview); code != http.StatusOK || preview.Reachable {
		t.Fatalf("preview unreachable resource = %d %+v, want Reachable=false", code, preview)
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": privResource.ID}, nil); code != http.StatusBadRequest {
		t.Fatalf("trigger unreachable probe = %d, want 400", code)
	}

	// 4. Start a real ocellus-node + mock OpenAI API server and run an end-to-end probe
	openAISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("openai-organization", "org-live-e2e")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4.1"},{"id":"o4-mini"}]}`))
	}))
	t.Cleanup(openAISrv.Close)

	center := httptest.NewServer(e.h)
	t.Cleanup(center.Close)
	node1, nodeToken := createNode(t, e, fmt.Sprintf("probe-node-%d", time.Now().UnixNano()))
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "probe-node1-default",
		"hops":            []map[string]any{{"kind": "node", "node_id": node1.ID}},
		"is_default":      true,
	}, nil); code != http.StatusCreated {
		t.Fatalf("create org node1 default bridge = %d", code)
	}

	nctx, stopNode := context.WithCancel(ctx)
	defer stopNode()
	nodeDone := make(chan error, 1)
	go func() {
		nodeDone <- nodeexec.Run(nctx, nodeexec.Config{
			Gateway:         center.URL,
			Token:           nodeToken,
			Name:            "probe-runner",
			Capacity:        2,
			PortConcurrency: 8,
			Version:         "test",
			StateDir:        t.TempDir(),
			Ports:           []int{80},
			Logger:          slog.New(slog.NewTextHandler(testLog{t}, nil)),
		})
	}()

	// Wait until node heartbeats online
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var nodes struct {
			Items []struct {
				Online bool `json:"online"`
			} `json:"items"`
		}
		e.do(t, "GET", "/api/v1/nodes?limit=200", nil, &nodes)
		anyOnline := false
		for _, n := range nodes.Items {
			if n.Online {
				anyOnline = true
			}
		}
		if anyOnline {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	var apiResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "openai",
		"title":           "OpenAI Prod Key",
		"address":         openAISrv.URL,
		"password":        "sk-live-secret-token",
	}, &apiResource); code != http.StatusCreated {
		t.Fatalf("create openai resource = %d", code)
	}

	var triggered struct {
		Probe probe.Probe     `json:"probe"`
		Route probe.RoutePlan `json:"route"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{
		"resource_id": apiResource.ID,
		"remark":      "verify prod key",
	}, &triggered); code != http.StatusCreated || !triggered.Route.Reachable {
		t.Fatalf("trigger openai probe = %d %+v", code, triggered)
	}

	// Poll probe completion
	var finalProbe probe.Probe
	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/%d", triggered.Probe.ID), nil, &finalProbe); code != http.StatusOK {
			t.Fatalf("get probe = %d", code)
		}
		if finalProbe.Status == probe.StatusSucceeded || finalProbe.Status == probe.StatusFailed {
			break
		}
		time.Sleep(80 * time.Millisecond)
	}
	if finalProbe.Status != probe.StatusSucceeded {
		t.Fatalf("probe did not succeed: %+v", finalProbe)
	}
	var resMap map[string]any
	_ = json.Unmarshal(finalProbe.Result, &resMap)
	if resMap["valid"] != true {
		t.Fatalf("probe result valid != true: %+v", resMap)
	}

	stopNode()
	if err := <-nodeDone; err != nil {
		t.Fatalf("nodeexec.Run error: %v", err)
	}

	// 5. Verify single-hop secondary resource backfill via node complete endpoint (no cascading probe created!)
	n2, n2Token := createNode(t, e, fmt.Sprintf("ssh-sim-%d", time.Now().UnixNano()))
	nc := newNodeCall(t, e, n2Token)
	nc.heartbeat()
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "probe-node2-default",
		"hops":            []map[string]any{{"kind": "node", "node_id": n2.ID}},
		"is_default":      true,
	}, nil); code != http.StatusCreated {
		t.Fatalf("create org node2 default bridge = %d", code)
	}

	sshIP := fmt.Sprintf("198.51.%d.%d", 10+(time.Now().UnixNano()/1000)%200, 10+time.Now().UnixNano()%230)
	sshHost, err := e.admit(org.ID, 0, sshIP)
	if err != nil {
		t.Fatal(err)
	}
	var sshResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         sshHost.ID,
		"kind":            "ssh",
		"address":         sshIP + ":22",
		"username":        "ubuntu",
		"password":        "jump-pass",
	}, &sshResource); code != http.StatusCreated {
		t.Fatalf("create ssh resource = %d", code)
	}
	var sshTrig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": sshResource.ID}, &sshTrig); code != http.StatusCreated {
		t.Fatalf("trigger ssh probe = %d", code)
	}
	var claimOut nodeapi.Claim
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claimOut); code != http.StatusOK || len(claimOut.Probes) != 1 {
		t.Fatalf("claim ssh probe = %d probes=%d", code, len(claimOut.Probes))
	}
	if code, _ := nc.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", sshTrig.Probe.ID), nodeapi.ProbeResult{
		Valid:   true,
		Summary: "SSH ubuntu@" + sshIP,
		Networks: []nodeapi.DiscoveredNetwork{
			{Key: "local"},
			{Key: "lan", CIDR: "172.16.10.0/24", LocalIP: "172.16.10.5"},
		},
		Observations: []nodeapi.DiscoveredEndpoint{
			{NetworkKey: "local", IP: "127.0.0.1", Port: 5432, Protocol: "postgresql"},
		},
		Resources: []rule.ExtractedResource{{
			Kind:         "postgresql",
			Title:        "Local PG from .env",
			Address:      "127.0.0.1:5432",
			Username:     "app",
			Password:     "pg-pass-123",
			SourcePath:   "/srv/app/.env",
			SourceMethod: "process_env",
		}},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete ssh probe = %d", code)
	}

	// Secondary resource must exist in resources list, anchored to sshHost, AND zero automatic probes created for it!
	var resourcePage struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=postgresql", org.ID), nil, &resourcePage); code != http.StatusOK || len(resourcePage.Items) != 1 {
		t.Fatalf("expected 1 extracted postgresql resource, got %d %+v", code, resourcePage.Items)
	}
	secResource := resourcePage.Items[0]
	if secResource.SourceResourceID == nil || *secResource.SourceResourceID != sshResource.ID || secResource.HostID == nil || *secResource.HostID != sshHost.ID {
		t.Fatalf("secondary resource provenance mismatch: %+v", secResource)
	}
	var secProbes struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes?resource_id=%d", secResource.ID), nil, &secProbes); code != http.StatusOK || secProbes.Total != 0 {
		t.Fatalf("expected 0 auto-cascaded probes for secondary resource, got total=%d", secProbes.Total)
	}

	// SSH probe completion attached BOTH lan:host:<sshHost> and local:host:<sshHost> to the host; the secondary loopback resource
	// lives in the local plane, is pinned to no bridge, and its route is computed through the SSH login that stands on that plane.
	localHostNet, err := e.svc.Assets.NetworkByKey(ctx, fmt.Sprintf("local:host:%d", sshHost.ID))
	if err != nil {
		t.Fatalf("lookup local:host:%d network: %v", sshHost.ID, err)
	}
	lanHostNet, err := e.svc.Assets.NetworkByKey(ctx, fmt.Sprintf("lan:host:%d", sshHost.ID))
	if err != nil {
		t.Fatalf("lookup lan:host:%d network: %v", sshHost.ID, err)
	}
	if planes, err := e.svc.Assets.HostPlanes(ctx, []int64{sshHost.ID}); err != nil || !slices.Contains(planes[sshHost.ID], localHostNet.ID) || !slices.Contains(planes[sshHost.ID], lanHostNet.ID) {
		t.Fatalf("the host must stand on local (%d) and lan (%d), got %v (%v)", localHostNet.ID, lanHostNet.ID, planes[sshHost.ID], err)
	}
	if len(secResource.Route) != 0 || secResource.NetworkID == nil || *secResource.NetworkID != localHostNet.ID {
		t.Fatalf("secondary loopback resource must live in the local plane %d with no bridge, got %+v", localHostNet.ID, secResource)
	}
	var secPlanAuto bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", secResource.ID), nil, &secPlanAuto); code != http.StatusOK || !secPlanAuto.Reachable ||
		secPlanAuto.BridgeID != nil || len(secPlanAuto.Route) == 0 || secPlanAuto.Route[len(secPlanAuto.Route)-1].ResourceID != sshResource.ID {
		t.Fatalf("secondary loopback resource route plan = %d %+v, want Reachable=true computed through the login", code, secPlanAuto)
	}

	// What the backfill wrote reaches Motive as projections only (the extracted resource signals nothing of its own); the probe is
	// one probe.finished signal on the probed resource, listing the extracted resource, the local endpoint and the planes it ensured.
	e.settle(t)
	if got := e.signals(org.ID); slices.Contains(got, "resource.created "+hook.NodeID("resource", secResource.ID)) {
		t.Fatalf("Motive signals = %v, want the extracted resource reported by probe.finished only", got)
	}
	finished := e.probeFinished(t, org.ID, sshTrig.Probe.ID)
	if len(finished) != 1 || finished[0].NodeID != hook.NodeID("resource", sshResource.ID) || !strings.HasPrefix(finished[0].Key, "ocellus:journal:") {
		t.Fatalf("probe.finished signals = %+v, want one keyed by its journal entry on the SSH resource", finished)
	}
	sshReport := finished[0].Report
	if sshReport.Outcome != "valid" || !slices.Equal(sshReport.Resources, []string{hook.NodeID("resource", secResource.ID)}) ||
		len(sshReport.Assets) != 1 || !strings.HasSuffix(sshReport.Assets[0].Label, "/127.0.0.1:5432") || !sshReport.Assets[0].Created ||
		!slices.Contains(sshReport.Networks, localHostNet.Key) || !slices.Contains(sshReport.Networks, lanHostNet.Key) {
		t.Fatalf("SSH probe report = %+v, want valid with %s, the local PG endpoint and both planes", sshReport, hook.NodeID("resource", secResource.ID))
	}

	// Explicit bridge_id parameter still overrides the resource's inherent bridge_id for a single preview/run.
	var localBridge bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "ssh-local-host",
		"hops": []map[string]any{
			{"kind": "node", "node_id": n2.ID},
			{"kind": "resource", "resource_id": sshResource.ID},
		},
	}, &localBridge); code != http.StatusCreated {
		t.Fatalf("create explicit bridge for local:host:%d = %d", sshHost.ID, code)
	}
	var secPlan bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d&bridge_id=%d", secResource.ID, localBridge.ID), nil, &secPlan); code != http.StatusOK || !secPlan.Reachable || secPlan.BridgeID == nil || *secPlan.BridgeID != localBridge.ID || len(secPlan.Route) != 2 || secPlan.Route[1].ResourceID != sshResource.ID {
		t.Fatalf("secondary loopback resource explicit bridge override = %d %+v, want Reachable=true via localBridge #%d", code, secPlan, localBridge.ID)
	}

	// 6. Revoking a private-network node must fail its unreachable private probe instead of dropping assigned_node_id to public nodes.
	privNode, privToken := createNode(t, e, fmt.Sprintf("corp-node-%d", time.Now().UnixNano()))
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/nodes/%d", privNode.ID), map[string]any{"network_id": corpNet.ID}, nil); code != http.StatusOK {
		t.Fatalf("bind corp node network = %d", code)
	}
	privNC := newNodeCall(t, e, privToken)
	privNC.heartbeat()
	e.settle(t)

	var privTrig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code, body := e.doRaw(t, "POST", "/api/v1/probes", map[string]any{"resource_id": privResource.ID}, &privTrig); code != http.StatusCreated {
		t.Fatalf("trigger corp probe = %d %s", code, body)
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", privNode.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("revoke corp node = %d", code)
	}
	e.settle(t) // re-planning the probes locked to the node is a node.revoked reaction
	var afterRevoke probe.Probe
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/%d", privTrig.Probe.ID), nil, &afterRevoke); code != http.StatusOK {
		t.Fatalf("get probe after revoke = %d", code)
	}
	if afterRevoke.Status != probe.StatusFailed {
		t.Fatalf("private probe after revoking its only entry node = %+v, want status=failed", afterRevoke)
	}
	e.settle(t)
	if got := e.probeFinished(t, org.ID, privTrig.Probe.ID); len(got) != 1 || got[0].NodeID != hook.NodeID("resource", privResource.ID) ||
		got[0].Report.Outcome != "failed" || got[0].Report.Error != afterRevoke.Error {
		t.Fatalf("probe.finished of the failed private probe = %+v, want a failure stating %q", got, afterRevoke.Error)
	}
	// Public node MUST NOT receive the revoked private probe.
	var pubClaim nodeapi.Claim
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &pubClaim); code != http.StatusOK || len(pubClaim.Probes) != 0 {
		t.Fatalf("public node must not claim revoked private probe: code=%d probes=%+v", code, pubClaim.Probes)
	}

	// 7. MergeNetworks via HTTP: verify merge-preview, unanchored candidate disambiguation, topology snapshot, host detail & resource views.
	var dupNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("dup-lan-%d", time.Now().UnixNano()),
		"name":            "Dup LAN",
		"cidr":            "10.20.1.0/24",
	}, &dupNet); code != http.StatusCreated {
		t.Fatalf("create dup network = %d", code)
	}
	dupHost, err := e.admit(org.ID, dupNet.ID, "10.20.1.50")
	if err != nil {
		t.Fatal(err)
	}
	uniqueHost, _, err := e.svc.Assets.RecordHost(ctx, admin, asset.HostRegisterInput{NetworkID: dupNet.ID, Key: "10.20.1.99", SourceHostID: sshHost.ID, SourceMethod: "arp"})
	if err != nil {
		t.Fatal(err)
	}

	// An unanchored private resource whose address names member hosts in both corpNet and dupNet stays unanchored and returns
	// disambiguation candidates in /probes/preview (the provenance fields are not part of the REST input).
	var ambigResource wiring.ResourceView
	if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "postgresql",
		"address":         "10.20.1.50:5432",
		"username":        "postgres",
		"password":        "ambig-pass",
	}, &ambigResource); code != http.StatusCreated || ambigResource.HostID != nil {
		t.Fatalf("create ambiguous resource = %d %s", code, body)
	}
	var ambigPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", ambigResource.ID), nil, &ambigPreview); code != http.StatusOK || ambigPreview.Reachable || len(ambigPreview.Candidates) < 2 {
		t.Fatalf("ambiguous preview = %d %+v, want Reachable=false and >=2 candidates", code, ambigPreview)
	}

	var dupResource wiring.ResourceView
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         dupHost.ID,
		"kind":            "mysql",
		"address":         "10.20.1.50:3306",
		"username":        "root",
		"password":        "dup-pass",
	}, &dupResource); code != http.StatusCreated {
		t.Fatalf("create dup host resource = %d", code)
	}
	if dupResource.HostKey != dupHost.Key || dupResource.NetworkID == nil || *dupResource.NetworkID != dupNet.ID || dupResource.NetworkKey != dupNet.Key {
		t.Fatalf("dupResource host enrichment mismatch: %+v", dupResource)
	}

	// Verify resource filters source_resource_id and source_host_id.
	var byParent struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?source_resource_id=%d", sshResource.ID), nil, &byParent); code != http.StatusOK || len(byParent.Items) != 1 || byParent.Items[0].ID != secResource.ID {
		t.Fatalf("filter by source_resource_id = %d %+v", code, byParent.Items)
	}
	var bySrcHost struct {
		Total int `json:"total"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?source_host_id=%d", sshHost.ID), nil, &bySrcHost); code != http.StatusOK || bySrcHost.Total < 1 {
		t.Fatalf("filter by source_host_id = %d total=%d, want the extracted resources", code, bySrcHost.Total)
	}

	// The settled SSH probe left a bridge covering the jump host's local plane, which the plane ledger counts.
	var ledger httpx.Page[wiring.NetworkView]
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?organization_id=%d", org.ID), nil, &ledger); code != http.StatusOK {
		t.Fatalf("list networks = %d", code)
	}
	coveredLocal := false
	for _, n := range ledger.Items {
		if n.Kind == "local" && n.OwnerHostID != nil && *n.OwnerHostID == sshHost.ID && n.Bridges >= 1 {
			coveredLocal = true
		}
	}
	if !coveredLocal {
		t.Fatalf("expected a bridge covering sshHost's local plane, got %+v", ledger)
	}

	// Verify /api/v1/graph: one node and two layers of neighbours, each neighbour with its child count and its own groups.
	// The jump host is reached through the resource that logs in to it although it is not an organization host; findings
	// of every status hang under the asset they affect, the open one first.
	var openFinding, fixedFinding struct {
		ID int64 `json:"id"`
	}
	for _, f := range []struct {
		status string
		into   any
	}{{"fixed", &fixedFinding}, {"confirmed", &openFinding}} {
		// A finding is created confirmed; fixed is a later step of its lifecycle.
		var created wiring.FindingView
		if code := e.do(t, "POST", "/api/v1/findings", map[string]any{
			"organization_id": org.ID,
			"title":           "Weak SSH password (" + f.status + ")",
			"severity":        "high",
			"category":        "authentication-failures",
			"asset_refs":      []string{"198.51.100.77:22"},
		}, &created); code != http.StatusCreated {
			t.Fatalf("create %s finding = %d", f.status, code)
		}
		if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/findings/%d", created.ID), map[string]any{"status": f.status}, f.into); code != http.StatusOK {
			t.Fatalf("move the finding to %s = %d", f.status, code)
		}
	}
	// The relations are read the way the session's ocellus__graph_get reads them: one layer around a node.
	graphOf := func(kind string, id, orgID int64) wiring.GraphView {
		t.Helper()
		v, err := e.svc.Graph(orgID).Around(context.Background(), kind, id)
		if err != nil {
			t.Fatalf("get graph of %s:%d: %v", kind, id, err)
		}
		return v
	}
	group := func(v wiring.GraphView, rel, dir, kind string) wiring.GraphGroup {
		t.Helper()
		for _, g := range v.Groups {
			if g.Rel == rel && g.Dir == dir && g.Kind == kind {
				return g
			}
		}
		t.Fatalf("graph of %s has no %s %s group of %s (groups %+v)", v.Node.Key, dir, rel, kind, v.Groups)
		return wiring.GraphGroup{}
	}
	has := func(g wiring.GraphGroup, id int64) wiring.GraphNode {
		t.Helper()
		for _, n := range g.Nodes {
			if n.ID == id {
				return n
			}
		}
		t.Fatalf("graph group %s/%s lacks #%d (nodes %+v)", g.Rel, g.Dir, id, g.Nodes)
		return wiring.GraphNode{}
	}

	resource := graphOf("resource", sshResource.ID, org.ID)
	if resource.Node.Label == "" || resource.Node.Status != "valid" || resource.Node.Children < 2 {
		t.Fatalf("graph ssh resource node = %+v", resource.Node)
	}
	if n := has(group(resource, "grants", "out", "host"), sshHost.ID); n.Children == 0 {
		t.Fatalf("the jump host should carry its child count, got %+v", n)
	}
	has(group(resource, "derived", "out", "resource"), secResource.ID)

	jump := graphOf("host", sshHost.ID, org.ID)
	if local := group(jump, "owns", "out", "network"); len(local.Nodes) != 1 || local.Nodes[0].Type != "local" || local.Nodes[0].Children == 0 {
		t.Fatalf("the jump host's local plane (with its host) = %+v", local)
	}
	has(group(jump, "derived", "out", "host"), uniqueHost.ID)
	if g := group(jump, "harvested", "out", "resource"); g.Total < 1 {
		t.Fatalf("the jump host's harvested resources = %+v, want the extracted ones", g)
	}
	// Parents are read like children
	has(group(jump, "grants", "in", "resource"), sshResource.ID)
	var grants wiring.GraphPage
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/host/%d/links?organization_id=%d&rel=grants&dir=in&end=resource", sshHost.ID, org.ID), nil, &grants); code != http.StatusOK || !slices.ContainsFunc(grants.Nodes, func(n wiring.GraphNode) bool { return n.ID == sshResource.ID }) {
		t.Fatalf("expand the jump host's grants = %d %+v", code, grants)
	}
	var planes wiring.GraphPage
	// The jump host is a member of the organization (its resources anchor on it), so inside the organization the public plane lists it.
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/host/%d/links?organization_id=%d&rel=member&dir=in&end=network", sshHost.ID, org.ID), nil, &planes); code != http.StatusOK || !slices.ContainsFunc(planes.Nodes, func(n wiring.GraphNode) bool { return n.ID == asset.PublicNetworkID }) {
		t.Fatalf("inside the organization the public plane lists its member host: %d %+v", code, planes)
	}
	leaf := graphOf("finding", openFinding.ID, org.ID)
	if leaf.Node.Children != 0 || group(leaf, "affected_by", "in", "asset").Total != 1 || group(leaf, "has_finding", "in", "organization").Total != 1 {
		t.Fatalf("a finding has no children yet and two parents: %+v", leaf)
	}
	if hit := group(leaf, "affected_by", "in", "asset").Nodes; len(hit) != 1 {
		t.Fatalf("a finding's parents are read: %+v", hit)
	}
	var affected wiring.GraphPage
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/finding/%d/links?organization_id=%d&rel=affected_by&dir=in&end=asset", openFinding.ID, org.ID), nil, &affected); code != http.StatusOK || len(affected.Nodes) != 1 || affected.Nodes[0].Label != "198.51.100.77:22" || affected.Nodes[0].Children != 2 {
		t.Fatalf("the asset a finding affects, with both its findings counted = %d %+v", code, affected)
	}
	risk := group(graphOf("asset", affected.Nodes[0].ID, org.ID), "affected_by", "out", "finding")
	if risk.Total != 2 || risk.Nodes[0].ID != openFinding.ID || risk.Nodes[0].Type != "high" || risk.Nodes[1].ID != fixedFinding.ID {
		t.Fatalf("findings under the asset, open first = %+v", risk)
	}

	plane := group(graphOf("network", dupNet.ID, org.ID), "member", "out", "host")
	has(plane, dupHost.ID)
	has(plane, uniqueHost.ID)

	home := graphOf("organization", org.ID, org.ID)
	has(group(home, "has_network", "out", "network"), dupNet.ID)
	resources := group(home, "has_resource", "out", "resource")
	if total := group(home, "has_finding", "out", "finding").Total; total != 2 || resources.Total < 4 {
		t.Fatalf("organization groups = %+v", home.Groups)
	}
	var rest wiring.GraphPage
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/organization/%d/links?organization_id=%d&rel=has_resource&dir=out&end=resource&offset=1", org.ID, org.ID), nil, &rest); code != http.StatusOK || rest.Total != resources.Total || len(rest.Nodes) != min(resources.Total-1, wiring.GraphPageSize) || rest.Nodes[0].ID != resources.Nodes[1].ID {
		t.Fatalf("next page of the organization's resources = %d %+v", code, rest)
	}
	has(group(graphOf("all", 0, 0), "has_organization", "out", "organization"), org.ID)
	for _, path := range []string{
		fmt.Sprintf("/api/v1/graph/all/0/links?organization_id=%d&rel=has_organization&dir=out&end=organization", org.ID),
		"/api/v1/graph/host/999999999/links?rel=member&dir=in&end=network",
		"/api/v1/graph/planet/1/links?rel=member&dir=in&end=network",
		fmt.Sprintf("/api/v1/graph/host/%d/links?organization_id=999999&rel=member&dir=in&end=network", sshHost.ID),
	} {
		if code := e.do(t, "GET", path, nil, nil); code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", path, code)
		}
	}

	// Verify provenance tagging and the network relations (in_network, resident) in the graph.
	if derivedGroup := group(resource, "derived", "out", "resource"); !derivedGroup.Provenance {
		t.Fatalf("derived resource group must be marked provenance=true, got %+v", derivedGroup)
	}
	if harvestedGroup := group(jump, "harvested", "out", "resource"); !harvestedGroup.Provenance {
		t.Fatalf("harvested resource group must be marked provenance=true, got %+v", harvestedGroup)
	}
	var harvestedPage wiring.GraphPage
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/host/%d/links?organization_id=%d&rel=harvested&dir=out&end=resource", sshHost.ID, org.ID), nil, &harvestedPage); code != http.StatusOK || !harvestedPage.Provenance {
		t.Fatalf("a page of a lineage group is marked provenance=true: %d %+v", code, harvestedPage)
	}
	if inNet := group(resource, "in_network", "in", "network"); inNet.Provenance || inNet.Total != 1 || inNet.Nodes[0].ID != asset.PublicNetworkID {
		t.Fatalf("ssh resource must link to its address-space network via in_network, got %+v", inNet)
	}
	if resident := group(graphOf("network", asset.PublicNetworkID, org.ID), "resident", "out", "node"); resident.Total < 1 {
		t.Fatalf("public network must list active resident nodes, got %+v", resident)
	}

	// Verify /api/v1/graph/topology returns the planes with live plans, nodes, bridges, hosts and resources.
	// Another organization's private host attached to the public plane stays out of this organization's topology.
	other := e.org(t, "topology-other")
	var otherNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{"organization_id": other.ID, "slug": fmt.Sprintf("other-%d", time.Now().UnixNano()), "name": "Other LAN"}, &otherNet); code != http.StatusCreated {
		t.Fatalf("create the other organization's network = %d", code)
	}
	otherHost, err := e.admit(other.ID, otherNet.ID, "10.77.0.5")
	if err != nil {
		t.Fatalf("admit the other organization's host: %v", err)
	}
	if err := e.svc.Assets.AttachHostNetwork(ctx, admin, other.ID, otherHost.ID, asset.PublicNetworkID, ""); err != nil {
		t.Fatalf("attach the other organization's host to the public plane: %v", err)
	}
	// A secret without an address lives in no address space: it is not awaiting a plane.
	var secret struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{"organization_id": org.ID, "kind": "other", "title": "Topology API token", "password": "tok-topology"}, &secret); code != http.StatusCreated {
		t.Fatalf("create the addressless secret = %d", code)
	}
	var topo wiring.TopologyView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/graph/topology?organization_id=%d&focus=resource:%d", org.ID, secResource.ID), nil, &topo); code != http.StatusOK {
		t.Fatalf("GET /api/v1/graph/topology = %d", code)
	}
	if topo.OrganizationID != org.ID || topo.Organization == nil || topo.Organization.ID != org.ID || len(topo.Nodes) < 1 || len(topo.Bridges) < 1 || len(topo.Networks) < 2 {
		t.Fatalf("unexpected topology summary: org=%+v nodes=%d bridges=%d networks=%d", topo.Organization, len(topo.Nodes), len(topo.Bridges), len(topo.Networks))
	}
	// A plane's totals are its member and in_network groups' totals, the ones its "+N" rings page through.
	for _, n := range topo.Networks {
		if n.ID != dupNet.ID {
			continue
		}
		if members := group(graphOf("network", n.ID, org.ID), "member", "out", "host"); n.Hosts != members.Total {
			t.Fatalf("plane %d hosts = %d, want its member total %d", n.ID, n.Hosts, members.Total)
		}
	}
	if slices.ContainsFunc(topo.Hosts, func(h wiring.TopologyHost) bool { return h.ID == otherHost.ID }) {
		t.Fatalf("another organization's host is drawn in this organization's topology: %+v", topo.Hosts)
	}
	if slices.ContainsFunc(topo.Resources, func(r wiring.TopologyResource) bool { return r.ID == secret.ID }) {
		t.Fatalf("an addressless secret is not drawn as awaiting a plane (unlocated %d): %+v", topo.UnlocatedResources, topo.Resources)
	}
	if !slices.ContainsFunc(topo.Resources, func(r wiring.TopologyResource) bool { return r.ID == sshResource.ID && r.Foothold }) {
		t.Fatalf("the valid ssh resource is a foothold in topology, got %+v", topo.Resources)
	}
	if !slices.ContainsFunc(topo.Networks, func(n wiring.TopologyNetwork) bool {
		return n.Kind == "local" && n.Plan.Reachable && len(n.Plan.Route) == 2
	}) {
		t.Fatalf("expected reachable 2-hop plan for sshHost local plane in topology, got %+v", topo.Networks)
	}
	if !slices.ContainsFunc(topo.Networks, func(n wiring.TopologyNetwork) bool {
		return n.ID == dupNet.ID && !n.Plan.Reachable && n.Plan.Mode == "unreachable"
	}) {
		t.Fatalf("expected isolated private network %d to report unreachable in topology, got %+v", dupNet.ID, topo.Networks)
	}
	if !slices.ContainsFunc(topo.Resources, func(r wiring.TopologyResource) bool {
		return r.ID == secResource.ID && r.SourceResourceID != nil && *r.SourceResourceID == sshResource.ID
	}) {
		t.Fatalf("expected focused secondary resource with provenance in topology, got %+v", topo.Resources)
	}
	if !slices.ContainsFunc(topo.Hosts, func(h wiring.TopologyHost) bool { return h.ID == sshHost.ID && h.LocalNetworkID > 0 }) {
		t.Fatalf("expected the jump host with its local plane in topology, got %+v", topo.Hosts)
	}

	// Verify /api/v1/hosts/{host} includes local_network, local_assets, and derived_hosts.
	var sshHostDetail struct {
		LocalNetwork *asset.Network    `json:"local_network"`
		LocalAssets  []asset.Asset     `json:"local_assets"`
		DerivedHosts []asset.HostBrief `json:"derived_hosts"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/hosts/%s", sshHost.Key), nil, &sshHostDetail); code != http.StatusOK {
		t.Fatalf("get sshHost detail = %d", code)
	}
	if sshHostDetail.LocalNetwork == nil || len(sshHostDetail.LocalAssets) == 0 || len(sshHostDetail.DerivedHosts) == 0 {
		t.Fatalf("sshHost detail missing local_network/local_assets/derived_hosts: %+v", sshHostDetail)
	}

	// Verify /api/v1/networks/merge-preview before merging dupNet -> corpNet.
	var mergePrev asset.NetworkMergePreview
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks/merge-preview?source_network_id=%d&target_network_id=%d", dupNet.ID, corpNet.ID), nil, &mergePrev); code != http.StatusOK {
		t.Fatalf("get merge preview = %d", code)
	}
	if mergePrev.DirectMoveCount != 1 || len(mergePrev.Conflicts) != 1 || mergePrev.ResourcesRebound != 1 || len(mergePrev.RewriteExamples) != 1 {
		t.Fatalf("unexpected merge preview: %+v", mergePrev)
	}

	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": dupNet.ID,
		"target_network_id": corpNet.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("merge dup network into corpNet = %d", code)
	}
	var reboundResource wiring.ResourceView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", dupResource.ID), nil, &reboundResource); code != http.StatusOK {
		t.Fatalf("get rebound resource = %d", code)
	}
	if reboundResource.HostID == nil || *reboundResource.HostID != privHost.ID || reboundResource.NetworkID == nil || *reboundResource.NetworkID != corpNet.ID {
		t.Fatalf("resource host_id after network merge = %+v, want host=%d net=%d", reboundResource, privHost.ID, corpNet.ID)
	}
}

// probeReport 是 probe.finished 信号带的探针结局.
type probeReport struct {
	ProbeID   int64         `json:"probe_id"`
	Status    string        `json:"status"`
	Outcome   string        `json:"outcome"`
	Summary   string        `json:"summary"`
	Error     string        `json:"error"`
	Resources []string      `json:"resources"`
	Assets    []reportAsset `json:"assets"`
	Hosts     []reportHost  `json:"hosts"`
	Networks  []string      `json:"networks"`
}

type probeSignal struct {
	motiveSignal
	Report probeReport
}

// probeFinished 是组织收到的探针 probeID 的 probe.finished 信号.
func (e *e2e) probeFinished(t *testing.T, org, probeID int64) []probeSignal {
	t.Helper()
	var out []probeSignal
	for _, s := range e.signalsOf(org, "probe.finished") {
		var r probeReport
		if err := json.Unmarshal(s.Report, &r); err != nil {
			t.Fatalf("decode probe.finished report %s: %v", s.Report, err)
		}
		if r.ProbeID == probeID {
			out = append(out, probeSignal{motiveSignal: s, Report: r})
		}
	}
	return out
}

// TestProbeObservationsPassTheAdmissionGate: 探针的观测经入组织闸门: 命中排除规则的什么也不写 (主机库里也没有), 结果里按原因略过;
// 别的以 derived 自被探测主机入组织 (局部平面上的回环服务也是), 观测被探测主机自己的不改它的成员关系.
func TestProbeObservationsPassTheAdmissionGate(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	org := e.org(t, "probe-observe")
	n, token := createNode(t, e, fmt.Sprintf("observe-node-%d", time.Now().UnixNano()))
	nc := newNodeCall(t, e, token)
	nc.heartbeat()
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": "observe-default",
		"hops": []map[string]any{{"kind": "node", "node_id": n.ID}}, "is_default": true}, nil); code != http.StatusCreated {
		t.Fatalf("create default bridge = %d", code)
	}
	stamp := time.Now().UnixNano()
	anchorIP, blocked := fmt.Sprintf("198.51.%d.%d", 1+stamp/1000%200, 1+stamp%200), fmt.Sprintf("203.0.%d.%d", 1+stamp/1000%200, 1+stamp%200)
	if code := e.do(t, "POST", "/api/v1/exclusions", map[string]any{"organization_id": org.ID, "pattern": blocked, "category": "custom", "reason": "out of scope"}, nil); code != http.StatusCreated {
		t.Fatalf("create exclusion = %d", code)
	}
	anchor := e.member(t, org.ID, 0, anchorIP)
	var resource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{"organization_id": org.ID, "host_id": anchor.ID, "kind": "ssh",
		"address": anchorIP + ":22", "username": "root", "password": "observe-pass"}, &resource); code != http.StatusCreated {
		t.Fatalf("create resource = %d", code)
	}
	var trig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": resource.ID}, &trig); code != http.StatusCreated {
		t.Fatalf("trigger = %d", code)
	}
	var claim nodeapi.Claim
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claim); code != http.StatusOK || len(claim.Probes) != 1 {
		t.Fatalf("claim = %d %+v", code, claim.Probes)
	}
	if code, body := nc.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", trig.Probe.ID), nodeapi.ProbeResult{Valid: true,
		Networks: []nodeapi.DiscoveredNetwork{{Key: "local"}},
		Observations: []nodeapi.DiscoveredEndpoint{
			{IP: blocked, Port: 3306, Protocol: "mysql"},
			{NetworkKey: "local", IP: "127.0.0.1", Port: 6379, Protocol: "redis"},
			{Port: 22, Protocol: "ssh"},
		},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete = %d %s", code, body)
	}

	if _, err := e.svc.Assets.HostByKey(ctx, blocked); err == nil {
		t.Fatal("the excluded observation wrote a host into the world library")
	}
	got, err := e.svc.Probes.Get(ctx, trig.Probe.ID)
	if err != nil {
		t.Fatal(err)
	}
	var result struct {
		Assets  int                 `json:"assets_upserted"`
		Skipped []map[string]string `json:"skipped"`
	}
	_ = json.Unmarshal(got.Result, &result)
	if result.Assets != 2 || !slices.ContainsFunc(result.Skipped, func(m map[string]string) bool { return m["target"] == blocked && m["reason"] == "excluded" }) {
		t.Fatalf("probe result = %s, want two assets and the excluded endpoint skipped", got.Result)
	}
	local, err := e.svc.Assets.NetworkByKey(ctx, fmt.Sprintf("local:host:%d", anchor.ID))
	if err != nil {
		t.Fatal(err)
	}
	loop, err := e.svc.Assets.HostByKey(ctx, local.Key+"/127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	entries := func(hostID int64) []string {
		t.Helper()
		rows, err := e.db.QueryContext(ctx, `SELECT source || ':' || COALESCE(source_host_id::text, '') FROM organization_hosts
			WHERE organization_id = $1 AND host_id = $2 ORDER BY id`, org.ID, hostID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	if got := entries(loop.ID); !slices.Equal(got, []string{fmt.Sprintf("derived:%d", anchor.ID)}) {
		t.Fatalf("loopback service memberships = %v, want derived from the probed host %d", got, anchor.ID)
	}
	if got := entries(anchor.ID); !slices.Equal(got, []string{"registered:"}) {
		t.Fatalf("probed host memberships = %v, want its own registered entry only", got)
	}
	joined := e.entries(t, org.ID, journal.KindHost, loop.ID)
	if len(joined) != 1 || joined[0].Entry.Op != journal.OpJoined || joined[0].Entry.Detail["source"] != asset.SourceDerived {
		t.Fatalf("loopback service journal = %+v, want joined as derived", joined)
	}
}
