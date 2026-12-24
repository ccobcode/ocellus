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

	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
)

// 会话读到的略过原因只有一份（keptOut）：提示词、结果里的说明与 Motive 的执行约定都是这一句，包里别处不另写一份；graph_node_id 的等待
// 上限照 hook.MotiveWait 说。
func TestSessionFacingTextNamesTheSkipReasonsOnce(t *testing.T) {
	contract, err := os.ReadFile("../../../../plugins/motive/prompts/execution-contract.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"prompt": sessionPrompt, "skipped note": skippedNote, "execution-contract.md": string(contract)} {
		if !strings.Contains(text, keptOut) {
			t.Errorf("%s does not state the skip reasons as %q", name, keptOut)
		}
	}
	for _, reason := range []string{"excluded", "network.foreign", "network.ownerless", "network.hostNotMember"} {
		if !strings.Contains(skippedNote, reason) {
			t.Errorf("the skipped note does not name the reason %s", reason)
		}
	}
	if want := fmt.Sprintf("up to %d seconds", int(hook.MotiveWait.Seconds())); !strings.Contains(sessionPrompt, want) || strings.Contains(sessionPrompt, "once the node is in the graph") {
		t.Errorf("the prompt does not state the graph_node_id wait as %q", want)
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var mentions int
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		mentions += strings.Count(string(src), "another organization's network")
	}
	if mentions != 1 {
		t.Errorf("the package spells out the skip reasons in %d places, want only keptOut", mentions)
	}
}

// decode 解一个成功的工具结果。
func decode(t *testing.T, name, output string, isError bool, out any) {
	t.Helper()
	if isError {
		t.Fatalf("%s failed: %s", name, output)
	}
	if err := json.Unmarshal([]byte(output), out); err != nil {
		t.Fatalf("decode %s output: %v (%s)", name, err, output)
	}
}

// 工具输出里的图节点编号（ocellus:<kind>:<id>）叫 graph_node_id；node_id 留给扫描节点的整数编号，输出里不再出现。
func graphNodeNamed(t *testing.T, name, output string) {
	t.Helper()
	if !strings.Contains(output, `"graph_node_id"`) || strings.Contains(output, `"node_id"`) {
		t.Fatalf("%s output = %s, want the graph node under graph_node_id and no node_id", name, output)
	}
}

// lastEntry 是一种实体在组织里最近的一条流水。
func (h *harness) lastEntry(t *testing.T, org int64, kind journal.Kind, id int64) journal.Entry {
	t.Helper()
	got := h.entries(t, org, kind, id)
	if len(got) == 0 {
		t.Fatalf("no %s %d entries in organization %d", kind, id, org)
	}
	return got[len(got)-1].Entry
}

// 会话工具经 Service 写入：发起人是会话，写工具等到本组织的 Motive 投递（Motive 回答得慢也是）再返回确定的 graph_node_id，被闸门略过的引用
// 写在结果里，会话不能把漏洞推过 draft 之外，读取限定在会话的组织。
func TestSessionToolsWriteThroughTheServices(t *testing.T) {
	h := newHarness(t, harnessOptions{deliver: true, motiveDelay: 150 * time.Millisecond})
	ctx := context.Background()
	p, org, other := h.p, h.org(t, "tools"), h.org(t, "tools-other")
	session := journal.Session(77, 0, "")
	env := &stubToolEnv{sessionID: 77, workspaceID: org.ID, outputLimit: 8000}
	n := time.Now().UnixNano()
	web, excluded := fmt.Sprintf("web-%d.tools.test", n), fmt.Sprintf("blocked-%d.tools.test", n)
	if _, _, err := h.svc.Organizations.UpsertExclusion(ctx, journal.User("admin"), organization.ExclusionInput{OrganizationID: org.ID, Pattern: excluded, Reason: "out of scope"}); err != nil {
		t.Fatal(err)
	}

	// host_register: the host joins by the session, its node is in Motive when the tool returns
	var reg struct {
		GraphNodeID string `json:"graph_node_id"`
	}
	res := call(t, p.hostRegisterTool(), env, map[string]any{"target": web})
	decode(t, "host_register", res.Output, res.IsError, &reg)
	graphNodeNamed(t, "host_register", res.Output)
	var hostID int64
	if _, err := fmt.Sscanf(reg.GraphNodeID, "ocellus:host:%d", &hostID); err != nil {
		t.Fatalf("host_register graph_node_id = %q", reg.GraphNodeID)
	}
	if e := h.lastEntry(t, org.ID, journal.KindHost, hostID); e.Op != journal.OpJoined || e.Actor != session {
		t.Fatalf("host_register journal = %+v, want joined by the session", e)
	}
	if !h.projected(org.ID, "upsert", reg.GraphNodeID) {
		t.Fatalf("host_register returned before Motive got %s", reg.GraphNodeID)
	}
	graphNodeNamed(t, "host_get", call(t, p.hostGetTool(), env, map[string]any{"host": web}).Output)
	if res := call(t, p.hostRegisterTool(), env, map[string]any{"target": excluded}); !res.IsError || !strings.Contains(res.Output, excluded) {
		t.Fatalf("host_register of an excluded target = %+v, want refused", res)
	}

	// asset_upsert: an asset on the registered host; an excluded host is refused as a whole
	var as struct {
		ID          int64  `json:"id"`
		GraphNodeID string `json:"graph_node_id"`
	}
	res = call(t, p.assetUpsertTool(), env, map[string]any{"host": web, "port": 443, "protocol": "https", "http_title": "Tools"})
	decode(t, "asset_upsert", res.Output, res.IsError, &as)
	graphNodeNamed(t, "asset_upsert", res.Output)
	if !strings.Contains(res.Output, `"host_graph_node_id"`) {
		t.Fatalf("asset_upsert output = %s, want the host's graph node under host_graph_node_id", res.Output)
	}
	if as.GraphNodeID != hook.NodeID("asset", as.ID) {
		t.Fatalf("asset_upsert graph_node_id = %q, want ocellus:asset:%d", as.GraphNodeID, as.ID)
	}
	if e := h.lastEntry(t, 0, journal.KindAsset, as.ID); e.Op != journal.OpCreated || e.Actor != session {
		t.Fatalf("asset_upsert journal = %+v, want created by the session", e)
	}
	if res := call(t, p.assetUpsertTool(), env, map[string]any{"host": excluded, "port": 80}); !res.IsError {
		t.Fatalf("asset_upsert on an excluded host = %s, want refused", res.Output)
	}

	// resource_upsert: the excluded host reference is skipped and reported, the resource is saved and in Motive
	var resource struct {
		Resource struct {
			ID     int64  `json:"id"`
			HostID *int64 `json:"host_id"`
		} `json:"resource"`
		GraphNodeID string `json:"graph_node_id"`
		Created     bool   `json:"created"`
		Skipped     []struct {
			Ref    string `json:"ref"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	res = call(t, p.resourceUpsertTool(), env, map[string]any{
		"kind": "ssh", "address": excluded + ":22", "username": "root", "password": "s3cret", "host": excluded, "basis_refs": []string{"l1"},
	})
	decode(t, "resource_upsert", res.Output, res.IsError, &resource)
	graphNodeNamed(t, "resource_upsert", res.Output)
	if !resource.Created || resource.Resource.HostID != nil || len(resource.Skipped) != 1 || resource.Skipped[0].Ref != excluded || resource.Skipped[0].Reason != "excluded" ||
		strings.Contains(res.Output, "s3cret") || strings.Contains(res.Output, "short_id") {
		t.Fatalf("resource_upsert = %s, want created without the excluded host, the skip reported, no secret", res.Output)
	}
	if e := h.lastEntry(t, org.ID, journal.KindResource, resource.Resource.ID); e.Op != journal.OpCreated || e.Actor != session {
		t.Fatalf("resource_upsert journal = %+v, want created by the session", e)
	}
	if resource.GraphNodeID != hook.NodeID("resource", resource.Resource.ID) || !h.projected(org.ID, "upsert", resource.GraphNodeID) || !h.signaled(org.ID, "resource.created", resource.GraphNodeID) {
		t.Fatalf("resource_upsert returned %q before Motive got its node and signal", resource.GraphNodeID)
	}
	res = call(t, p.resourceUpsertTool(), env, map[string]any{"kind": "ssh", "address": excluded + ":22", "username": "root", "password": "s3cret"})
	var again struct {
		Created bool `json:"created"`
	}
	decode(t, "resource_upsert again", res.Output, res.IsError, &again)
	if again.Created {
		t.Fatal("storing the same resource again must return the existing one")
	}

	// resource_update: a patch; resource_get records the value read
	res = call(t, p.resourceUpdateTool(), env, map[string]any{"id": resource.GraphNodeID, "title": "root on blocked"})
	if res.IsError || !strings.Contains(res.Output, `"title": "root on blocked"`) || !strings.Contains(res.Output, `"username": "root"`) {
		t.Fatalf("resource_update = %+v", res)
	}
	if e := h.lastEntry(t, org.ID, journal.KindResource, resource.Resource.ID); e.Op != journal.OpUpdated || e.Actor != session {
		t.Fatalf("resource_update journal = %+v, want updated by the session", e)
	}
	if res := call(t, p.resourceGetTool(), env, map[string]any{"id": resource.GraphNodeID}); res.IsError || !strings.Contains(res.Output, "s3cret") {
		t.Fatalf("resource_get = %+v", res)
	}
	if e := h.lastEntry(t, org.ID, journal.KindResource, resource.Resource.ID); e.Op != journal.OpValueRead || e.Actor != session {
		t.Fatalf("resource_get journal = %+v, want value_read by the session", e)
	}
	// 会话外（MCP 服务）的读取记在 ctx 写明的令牌名下，没有写明时读不到口令
	outside, input := &stubToolEnv{workspaceID: org.ID}, json.RawMessage(fmt.Sprintf(`{"id":%q}`, resource.GraphNodeID))
	if res := p.resourceGetTool().Call(ctx, outside, input); !res.IsError || strings.Contains(res.Output, "s3cret") {
		t.Fatalf("resource_get by nobody = %+v, want refused", res)
	}
	token := journal.System("mcp:7")
	if res := p.resourceGetTool().Call(journal.WithActor(ctx, token), outside, input); res.IsError || !strings.Contains(res.Output, "s3cret") {
		t.Fatalf("resource_get outside a session = %+v", res)
	}
	if e := h.lastEntry(t, org.ID, journal.KindResource, resource.Resource.ID); e.Op != journal.OpValueRead || e.Actor != token {
		t.Fatalf("resource_get journal = %+v, want value_read by the token", e)
	}

	// resource_route_set: pins a route through bridge domain, rejects self-loop, and clears with route: []
	if res := call(t, p.resourceRouteSetTool(), env, map[string]any{
		"id":    resource.GraphNodeID,
		"route": []map[string]any{{"kind": "resource", "resource_id": resource.Resource.ID}},
	}); !res.IsError {
		t.Fatalf("resource_route_set self-loop = %+v, want refused", res)
	}
	res = call(t, p.resourceRouteSetTool(), env, map[string]any{
		"id":    resource.GraphNodeID,
		"route": []map[string]any{{"kind": "proxy", "proxy_url": "socks5://203.0.113.10:1080"}},
	})
	if res.IsError || !strings.Contains(res.Output, "203.0.113.10:1080") {
		t.Fatalf("resource_route_set pin = %+v", res)
	}
	if e := h.lastEntry(t, org.ID, journal.KindResource, resource.Resource.ID); e.Op != journal.OpUpdated || e.Actor != session {
		t.Fatalf("resource_route_set pin journal = %+v, want updated by the session", e)
	}
	res = call(t, p.resourceRouteSetTool(), env, map[string]any{"id": resource.GraphNodeID, "route": []any{}})
	if res.IsError || strings.Contains(res.Output, "203.0.113.10:1080") {
		t.Fatalf("resource_route_set clear = %+v", res)
	}
	// via_bridge_id copies a bridge of this organization; another organization's bridge and a clear given together with it are refused.
	proxied := func(orgID int64, name, proxy string) int64 {
		b, err := h.svc.Bridges.Create(context.Background(), journal.User("admin"), bridge.CreateInput{OrganizationID: orgID, Name: name,
			Hops: []bridge.Hop{{Kind: bridge.HopProxy, ProxyURL: proxy}}})
		if err != nil {
			t.Fatal(err)
		}
		return b.ID
	}
	mine, theirs := proxied(org.ID, "tools-egress", "socks5://203.0.113.11:1080"), proxied(other.ID, "other-egress", "socks5://203.0.113.12:1080")
	if res := call(t, p.resourceRouteSetTool(), env, map[string]any{"id": resource.GraphNodeID, "via_bridge_id": mine}); res.IsError || !strings.Contains(res.Output, "203.0.113.11:1080") {
		t.Fatalf("resource_route_set via_bridge_id = %+v", res)
	}
	if res := call(t, p.resourceRouteSetTool(), env, map[string]any{"id": resource.GraphNodeID, "via_bridge_id": theirs}); !res.IsError {
		t.Fatalf("resource_route_set via another organization's bridge = %+v, want refused", res)
	}
	if res := call(t, p.resourceRouteSetTool(), env, map[string]any{"id": resource.GraphNodeID, "via_bridge_id": mine, "route": []any{}}); !res.IsError {
		t.Fatalf("resource_route_set with via_bridge_id and a clear = %+v, want refused", res)
	}

	// finding_create: a draft; the excluded target is skipped and reported, the registered host is linked
	var fnd struct {
		Finding struct {
			ID      int64   `json:"id"`
			Status  string  `json:"status"`
			HostIDs []int64 `json:"host_ids"`
		} `json:"finding"`
		GraphNodeID string `json:"graph_node_id"`
		Skipped     []struct {
			Ref string `json:"ref"`
		} `json:"skipped"`
	}
	res = call(t, p.findingCreateTool(), env, map[string]any{
		"title": "Exposed admin", "severity": "high", "category": "other", "summary": "admin panel without auth",
		"asset_refs": []string{web, excluded},
	})
	decode(t, "finding_create", res.Output, res.IsError, &fnd)
	graphNodeNamed(t, "finding_create", res.Output)
	if fnd.Finding.Status != "draft" || len(fnd.Finding.HostIDs) != 1 || fnd.Finding.HostIDs[0] != hostID || len(fnd.Skipped) != 1 || fnd.Skipped[0].Ref != excluded {
		t.Fatalf("finding_create = %s, want a draft on %s with %s skipped", res.Output, web, excluded)
	}
	if fnd.GraphNodeID != hook.NodeID("finding", fnd.Finding.ID) || !h.projected(org.ID, "upsert", fnd.GraphNodeID) {
		t.Fatalf("finding_create returned %q before Motive got it", fnd.GraphNodeID)
	}
	if e := h.lastEntry(t, org.ID, journal.KindFinding, fnd.Finding.ID); e.Op != journal.OpCreated || e.Actor != session {
		t.Fatalf("finding_create journal = %+v, want created by the session", e)
	}

	// finding_update: a session cannot move a finding past leaving draft; confirming it is a status change by the session
	if res := call(t, p.findingUpdateTool(), env, map[string]any{"id": fnd.GraphNodeID, "status": "fixed"}); !res.IsError || !strings.Contains(res.Output, "fixed") {
		t.Fatalf("finding_update to fixed = %+v, want refused", res)
	}
	if res := call(t, p.findingUpdateTool(), env, map[string]any{"id": fnd.GraphNodeID, "status": "confirmed"}); res.IsError || !strings.Contains(res.Output, `"status": "confirmed"`) {
		t.Fatalf("finding_update to confirmed = %+v", res)
	}
	if e := h.lastEntry(t, org.ID, journal.KindFinding, fnd.Finding.ID); e.Op != journal.OpStatusChanged || e.Actor != session {
		t.Fatalf("finding_update journal = %+v, want status_changed by the session", e)
	}

	// path_upsert is journaled by the session
	var path struct {
		ID int64 `json:"id"`
	}
	res = call(t, p.pathUpsertTool(), env, map[string]any{"url": "https://" + web + "/admin"})
	decode(t, "path_upsert", res.Output, res.IsError, &path)
	if e := h.lastEntry(t, org.ID, journal.KindPath, path.ID); e.Op != journal.OpCreated || e.Actor != session {
		t.Fatalf("path_upsert journal = %+v, want created by the session", e)
	}

	// graph_get: the topology around a node, grouped by relation; a group pages from where the last page ended
	type graphGroup struct {
		Rel   string `json:"rel"`
		Dir   string `json:"dir"`
		Kind  string `json:"kind"`
		Total int    `json:"total"`
		Nodes []struct {
			ID string `json:"id"`
		} `json:"nodes"`
		More *struct {
			Offset int `json:"offset"`
		} `json:"more"`
	}
	var around struct {
		Node struct {
			ID string `json:"id"`
		} `json:"node"`
		Groups []graphGroup `json:"groups"`
	}
	orgNode := fmt.Sprintf("ocellus:organization:%d", org.ID)
	res = call(t, p.graphGetTool(), env, map[string]any{"node": orgNode})
	decode(t, "graph_get", res.Output, res.IsError, &around)
	has := func(groups []graphGroup, rel, dir, id string) bool {
		for _, g := range groups {
			if g.Rel == rel && g.Dir == dir {
				for _, n := range g.Nodes {
					if n.ID == id {
						return true
					}
				}
			}
		}
		return false
	}
	if around.Node.ID != orgNode || !has(around.Groups, "has_resource", "out", resource.GraphNodeID) || !has(around.Groups, "has_finding", "out", fnd.GraphNodeID) {
		t.Fatalf("graph_get of the organization = %s, want its resource and finding", res.Output)
	}
	res = call(t, p.graphGetTool(), env, map[string]any{"node": reg.GraphNodeID})
	decode(t, "graph_get", res.Output, res.IsError, &around)
	if around.Node.ID != reg.GraphNodeID || !slices.ContainsFunc(around.Groups, func(g graphGroup) bool { return g.Rel == "member" && g.Dir == "in" }) {
		t.Fatalf("graph_get of the host = %s, want its network", res.Output)
	}
	var paged struct {
		Group graphGroup `json:"group"`
	}
	res = call(t, p.graphGetTool(), env, map[string]any{"node": orgNode, "rel": "has_resource", "dir": "out", "kind": "resource", "offset": 0})
	decode(t, "graph_get page", res.Output, res.IsError, &paged)
	if paged.Group.Total < 1 || !has([]graphGroup{paged.Group}, "has_resource", "out", resource.GraphNodeID) {
		t.Fatalf("graph_get page = %s, want the resources", res.Output)
	}
	if res := call(t, p.graphGetTool(), env, map[string]any{"node": "ocellus:session:1"}); !res.IsError {
		t.Fatalf("graph_get of an unknown kind = %s, want refused", res.Output)
	}

	// reads stay in the session's organization
	otherEnv := &stubToolEnv{sessionID: 78, workspaceID: other.ID, outputLimit: 8000}
	for _, node := range []string{reg.GraphNodeID, fnd.GraphNodeID, resource.GraphNodeID, orgNode} {
		if res := call(t, p.graphGetTool(), otherEnv, map[string]any{"node": node}); !res.IsError || !strings.Contains(res.Output, "not a node of this organization") {
			t.Fatalf("graph_get of %s from another organization = %+v, want refused", node, res)
		}
	}
	if res := call(t, p.hostGetTool(), otherEnv, map[string]any{"host": reg.GraphNodeID}); !res.IsError || !strings.Contains(res.Output, "not found") || strings.Contains(res.Output, web) {
		t.Fatalf("host_get from another organization = %+v, want not found without the host key", res)
	}
	if res := call(t, p.findingGetTool(), otherEnv, map[string]any{"id": fnd.GraphNodeID}); !res.IsError {
		t.Fatalf("finding_get from another organization = %s, want not found", res.Output)
	}
	if res := call(t, p.resourceSearchTool(), otherEnv, map[string]any{}); res.IsError || strings.Contains(res.Output, resource.GraphNodeID) || strings.Contains(res.Output, `"id": `+fmt.Sprint(resource.Resource.ID)+`,`) {
		t.Fatalf("resource_search from another organization = %+v, want none of this organization's", res)
	}
}
