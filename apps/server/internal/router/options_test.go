package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// 筛选框的选项按输入现查: 组织与网络平面的列表带 q 时只留名字 (或键, 网段) 含它的, 带 limit 时至多这么多个; 都不带时照旧是全部.
func TestOrganizationsAndNetworksAnswerOptionSearches(t *testing.T) {
	e := newE2E(t)
	tag := fmt.Sprintf("opt%d", time.Now().UnixNano()%1_000_000)
	a, b := e.org(t, tag+"-alpha"), e.org(t, tag+"-beta")

	var orgPage httpx.Page[organization.Organization]
	if code := e.do(t, "GET", "/api/v1/organizations?q="+strings.ToUpper(tag)+"-AL", nil, &orgPage); code != http.StatusOK || len(orgPage.Items) != 1 || orgPage.Items[0].ID != a.ID {
		t.Fatalf("q 不区分大小写只留匹配的: %d %+v", code, orgPage)
	}
	if code := e.do(t, "GET", "/api/v1/organizations?q="+tag+"&limit=1", nil, &orgPage); code != http.StatusOK || len(orgPage.Items) != 1 || orgPage.Items[0].ID != b.ID || orgPage.Total != 2 {
		t.Fatalf("limit 截断, 新建的在前, total 是全部匹配数: %d %+v", code, orgPage)
	}
	if code := e.do(t, "GET", "/api/v1/organizations?q="+tag+"&limit=1&offset=1", nil, &orgPage); code != http.StatusOK || len(orgPage.Items) != 1 || orgPage.Items[0].ID != a.ID {
		t.Fatalf("offset 翻到下一页: %d %+v", code, orgPage)
	}
	if code := e.do(t, "GET", "/api/v1/organizations?limit=201", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("limit 超过上限要拒绝: %d", code)
	}

	for _, n := range []map[string]any{
		{"organization_id": a.ID, "slug": tag + "-corp", "name": "Corp Intranet", "cidr": "10.20.0.0/16"},
		{"organization_id": a.ID, "slug": tag + "-branch", "name": "Branch LAN"},
	} {
		if code := e.do(t, "POST", "/api/v1/networks", n, nil); code != http.StatusCreated {
			t.Fatalf("create network: %d", code)
		}
	}
	var netPage httpx.Page[asset.Network]
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?organization_id=%d&q=10.20.", a.ID), nil, &netPage); code != http.StatusOK || len(netPage.Items) != 1 || netPage.Items[0].Name != "Corp Intranet" {
		t.Fatalf("网络平面按网段查: %d %+v", code, netPage)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?organization_id=%d&limit=2", a.ID), nil, &netPage); code != http.StatusOK || len(netPage.Items) != 2 {
		t.Fatalf("网络平面的 limit: %d %d", code, len(netPage.Items))
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?organization_id=%d&kind=public,private&q=%s", a.ID, tag), nil, &netPage); code != http.StatusOK || len(netPage.Items) != 2 {
		t.Fatalf("kind 可以是逗号分隔的几种: %d %+v", code, netPage)
	}
	branch := netPage.Items[0]
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?ids=%d,1", branch.ID), nil, &netPage); code != http.StatusOK || len(netPage.Items) != 2 || netPage.Items[0].ID != 1 || netPage.Items[1].ID != branch.ID {
		t.Fatalf("ids 只留这些编号的平面: %d %+v", code, netPage)
	}
	for _, bad := range []string{"kind=public,lan", "ids=x"} {
		if code := e.do(t, "GET", "/api/v1/networks?"+bad, nil, nil); code != http.StatusBadRequest {
			t.Fatalf("%s 要拒绝: %d", bad, code)
		}
	}
}

// 主机与节点的选择框: 主机按 ids 取选中项; 节点带 q, status, network_id 与 limit 现查, 按 ids 取选中项, 不带参数是全部.
func TestHostsAndNodesAnswerOptionSearches(t *testing.T) {
	e := newE2E(t)
	tag := fmt.Sprintf("opn%d", time.Now().UnixNano()%1_000_000)
	org := e.org(t, tag)
	regs := e.register(t, org.ID, map[string]any{"target": tag + "-a.test"}, map[string]any{"target": tag + "-b.test"})
	if len(regs) != 2 || regs[0].Host == nil || regs[1].Host == nil {
		t.Fatalf("register: %+v", regs)
	}
	var hosts struct {
		Items []wiring.HostView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d&ids=%d", org.ID, regs[1].Host.ID), nil, &hosts); code != http.StatusOK || len(hosts.Items) != 1 || hosts.Items[0].ID != regs[1].Host.ID {
		t.Fatalf("ids 只留这些编号的主机: %d %+v", code, hosts.Items)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d&q=%s-A&limit=1", org.ID, strings.ToUpper(tag)), nil, &hosts); code != http.StatusOK || len(hosts.Items) != 1 || hosts.Items[0].ID != regs[0].Host.ID {
		t.Fatalf("主机按 q 与 limit 现查: %d %+v", code, hosts.Items)
	}

	var created [2]struct {
		Node node.Node `json:"node"`
	}
	for i, name := range []string{tag + "-edge", tag + "-core"} {
		if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{"name": name, "network_id": 1}, &created[i]); code != http.StatusCreated {
			t.Fatalf("create node: %d", code)
		}
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", created[1].Node.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("revoke node: %d", code)
	}
	var nodePage httpx.Page[node.Node]
	if code := e.do(t, "GET", "/api/v1/nodes?q="+strings.ToUpper(tag), nil, &nodePage); code != http.StatusOK || len(nodePage.Items) != 2 || nodePage.Items[0].ID != created[1].Node.ID {
		t.Fatalf("节点按名字现查, 新建的在前: %d %+v", code, nodePage)
	}
	if code := e.do(t, "GET", "/api/v1/nodes?status=active&network_id=1&q="+tag, nil, &nodePage); code != http.StatusOK || len(nodePage.Items) != 1 || nodePage.Items[0].ID != created[0].Node.ID {
		t.Fatalf("节点按状态与平面筛: %d %+v", code, nodePage)
	}
	if code := e.do(t, "GET", "/api/v1/nodes?limit=1&q="+tag, nil, &nodePage); code != http.StatusOK || len(nodePage.Items) != 1 {
		t.Fatalf("节点的 limit: %d %d", code, len(nodePage.Items))
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/nodes?ids=%d", created[0].Node.ID), nil, &nodePage); code != http.StatusOK || len(nodePage.Items) != 1 || nodePage.Items[0].Name != tag+"-edge" {
		t.Fatalf("节点按 ids 取: %d %+v", code, nodePage)
	}
	if code := e.do(t, "GET", "/api/v1/nodes", nil, &nodePage); code != http.StatusOK || len(nodePage.Items) < 2 {
		t.Fatalf("不带参数是全部节点: %d %d", code, len(nodePage.Items))
	}
	for _, bad := range []string{"status=gone", "limit=201", "ids=0"} {
		if code := e.do(t, "GET", "/api/v1/nodes?"+bad, nil, nil); code != http.StatusBadRequest {
			t.Fatalf("%s 要拒绝: %d", bad, code)
		}
	}
}

// 组织台账的读数: 建组织本身是一次动静; 登记主机排了测绘作业, 排队时不算在干活, 节点领走执行时算进 running_jobs.
func TestOrganizationActivityCountsRunningJobsAndTheLatestWrite(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, fmt.Sprintf("activity%d", time.Now().UnixNano()%1_000_000))
	find := func() wiring.OrganizationActivity {
		t.Helper()
		var rows []wiring.OrganizationActivity
		if code := e.do(t, "GET", "/api/v1/organizations/activity", nil, &rows); code != http.StatusOK {
			t.Fatalf("activity status = %d", code)
		}
		for _, r := range rows {
			if r.OrganizationID == org.ID {
				return r
			}
		}
		t.Fatalf("activity lacks organization %d: %+v", org.ID, rows)
		return wiring.OrganizationActivity{}
	}
	before := find()
	if before.RunningJobs != 0 || before.LastActivityAt == nil {
		t.Fatalf("a new organization's activity = %+v, want no jobs and its creation as the latest write", before)
	}
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "items": []map[string]any{{"target": "203.0.113.77"}}}, nil); code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("register a host: %d", code)
	}
	queued := find()
	if queued.RunningJobs != 0 || queued.LastActivityAt == nil || queued.LastActivityAt.Before(*before.LastActivityAt) {
		t.Fatalf("activity after registering a host = %+v, want its queued survey not counted and a later write than %v", queued, before.LastActivityAt)
	}
	if _, err := e.db.ExecContext(context.Background(), `UPDATE surveys SET status = 'running' WHERE organization_id = $1`, org.ID); err != nil {
		t.Fatal(err)
	}
	if running := find(); running.RunningJobs != 1 {
		t.Fatalf("activity with the survey running = %+v, want one running job", running)
	}
}
