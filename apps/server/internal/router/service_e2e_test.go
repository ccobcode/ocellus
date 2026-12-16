package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// 这里是按写入模型新增的路由与跨领域后果的端到端测试: 每个都经真实的 Service, 断言流水条目与它们的后果 (Motive 的批次, 领域反应).

// ownerlessPlane 是一个无主的私网平面: 建它的组织被删除, 平面与上面的主机 (addr) 留下.
func (e *e2e) ownerlessPlane(t *testing.T, slug, addr string) (asset.Network, asset.Host) {
	t.Helper()
	ctx := context.Background()
	gone := e.org(t, slug+"-gone")
	n, _, err := e.svc.Assets.UpsertNetwork(ctx, admin, asset.NetworkUpsertInput{OrganizationID: gone.ID, Slug: fmt.Sprintf("%s-%d", slug, time.Now().UnixNano()), Name: slug, CIDR: "10.66.0.0/16"})
	if err != nil {
		t.Fatalf("create a plane: %v", err)
	}
	h := e.member(t, gone.ID, n.ID, addr)
	if err := e.svc.Organizations.Delete(ctx, admin, gone.ID); err != nil {
		t.Fatal(err)
	}
	if n, err = e.svc.Assets.GetNetwork(ctx, n.ID); err != nil || n.OrganizationID != nil {
		t.Fatalf("plane after its organization was deleted = %+v, %v; want it ownerless", n, err)
	}
	return n, h
}

// TestAssignAnOwnerlessPlane: POST /api/v1/networks/{id}/assign 把无主平面划给组织 (network.assigned), admit_hosts 让上面的主机逐台
// 经闸门入组织 (host.joined). 已有主人的平面不能改划.
func TestAssignAnOwnerlessPlane(t *testing.T) {
	e := newE2E(t)
	org, other := e.org(t, "assign"), e.org(t, "assign-other")
	plane, h := e.ownerlessPlane(t, "orphan", "10.66.0.7")
	createNodeIn(t, e, fmt.Sprintf("orphan-node-%d", time.Now().UnixNano()), plane.ID)
	// Registering a host on the ownerless plane is refused until the plane is assigned.
	var regs struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{{"target": "10.66.0.8"}}}, &regs); code != http.StatusOK || regs.Items[0].Error == "" {
		t.Fatalf("registering on an ownerless plane = %d %+v, want the item refused", code, regs)
	}

	var res asset.AssignResult
	if code, body := e.doRaw(t, "POST", fmt.Sprintf("/api/v1/networks/%d/assign", plane.ID), map[string]any{"organization_id": org.ID, "admit_hosts": true}, &res); code != http.StatusOK {
		t.Fatalf("assign = %d %s", code, body)
	}
	if !res.Assigned || res.Admitted != 1 || res.Network.OrganizationID == nil || *res.Network.OrganizationID != org.ID {
		t.Fatalf("assign result = %+v, want the plane assigned and its host admitted", res)
	}
	if got := ops(e.entries(t, org.ID, journal.KindNetwork, plane.ID)); !slices.Contains(got, "assigned") {
		t.Fatalf("plane journal = %v, want assigned", got)
	}
	if got := ops(e.entries(t, org.ID, journal.KindHost, h.ID)); !slices.Contains(got, "joined") {
		t.Fatalf("host journal = %v, want joined", got)
	}
	e.settle(t)
	if !slices.ContainsFunc(e.projected(org.ID), func(it motiveItem) bool { return it.NodeID == hook.NodeID("host", h.ID) && it.Op != "delete" }) {
		t.Fatalf("the admitted host never reached the organization's Motive: %+v", e.projected(org.ID))
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/networks/%d/assign", plane.ID), map[string]any{"organization_id": other.ID}, nil); code != http.StatusConflict {
		t.Fatalf("re-assigning an owned plane = %d, want 409", code)
	}
}

// TestCancelASurveyAndAProbe: 操作员取消在途的测绘与探针 (survey.finished cancelled, probe.finished cancelled); 已结束的探针 409.
func TestCancelASurveyAndAProbe(t *testing.T) {
	e := newE2E(t)
	onlinePublicNode(t, e)
	clearNodeQueue(t, e)
	org := e.org(t, "cancel")
	ip := fmt.Sprintf("198.19.%d.%d", 100+time.Now().UnixNano()/1000%100, 1+time.Now().UnixNano()%200)
	var regs struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/surveys", map[string]any{"organization_id": org.ID, "items": []map[string]any{{"target": ip}}}, &regs); code != http.StatusOK ||
		regs.Items[0].Survey == nil {
		t.Fatalf("create survey = %d %+v", code, regs)
	}
	id := regs.Items[0].Survey.ID
	var cancelled survey.Survey
	if code, body := e.doRaw(t, "POST", fmt.Sprintf("/api/v1/surveys/%d/cancel", id), nil, &cancelled); code != http.StatusOK || cancelled.Status != survey.StatusFailed ||
		!strings.Contains(cancelled.Error, "cancelled") {
		t.Fatalf("cancel survey = %d %s", code, body)
	}
	if got := e.entries(t, org.ID, journal.KindSurvey, id); !slices.Contains(ops(got), "finished") || got[len(got)-1].Entry.Actor != admin {
		t.Fatalf("survey journal = %v, want finished by the operator", ops(got))
	}
	_, tasks := e.do2Survey(t, id)
	for _, task := range tasks {
		if task.Status == survey.StatusQueued || task.Status == survey.StatusRunning {
			t.Fatalf("the cancelled survey's own task is still %s", task.Status)
		}
	}

	var resource wiring.ResourceView
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{"organization_id": org.ID, "kind": "openai", "address": "https://api.openai.example", "password": "sk-cancel"}, &resource); code != http.StatusCreated {
		t.Fatalf("create resource = %d", code)
	}
	var trig struct {
		Probe wiring.ProbeView `json:"probe"`
	}
	if code, body := e.doRaw(t, "POST", "/api/v1/probes", map[string]any{"resource_id": resource.ID}, &trig); code != http.StatusCreated {
		t.Fatalf("trigger = %d %s", code, body)
	}
	var p wiring.ProbeView
	if code, body := e.doRaw(t, "POST", fmt.Sprintf("/api/v1/probes/%d/cancel", trig.Probe.ID), nil, &p); code != http.StatusOK || p.Status != probe.StatusFailed {
		t.Fatalf("cancel probe = %d %s", code, body)
	}
	if got := e.entries(t, org.ID, journal.KindProbe, p.ID); got[len(got)-1].Entry.Op != journal.OpFinished || got[len(got)-1].Entry.Detail["cancelled"] != true {
		t.Fatalf("probe journal = %v, want finished (cancelled)", ops(got))
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/probes/%d/cancel", p.ID), nil, nil); code != http.StatusConflict {
		t.Fatalf("cancel a finished probe = %d, want 409", code)
	}
}

// TestHostLeavingFailsItsProbes: 主机移出组织的事务里, 这个组织锚定在它上的排队探针失败 (probe.finished, cause host.left); 同一台主机
// 在别的组织里的探针不动.
func TestHostLeavingFailsItsProbes(t *testing.T) {
	e := newE2E(t)
	onlinePublicNode(t, e)
	org, other := e.org(t, "leaving"), e.org(t, "leaving-other")
	ip := fmt.Sprintf("198.18.%d.%d", 1+time.Now().UnixNano()/1000%200, 1+time.Now().UnixNano()%200)
	probeOn := func(orgID int64) wiring.ProbeView {
		t.Helper()
		h := e.member(t, orgID, 0, ip)
		var resource wiring.ResourceView
		if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
			"organization_id": orgID, "kind": "ssh", "host_id": h.ID, "address": ip + ":22", "username": "root", "password": fmt.Sprint("pw-", orgID),
		}, &resource); code != http.StatusCreated {
			t.Fatalf("create resource = %d %s", code, body)
		}
		var trig struct {
			Probe wiring.ProbeView `json:"probe"`
		}
		if code, body := e.doRaw(t, "POST", "/api/v1/probes", map[string]any{"resource_id": resource.ID}, &trig); code != http.StatusCreated || trig.Probe.Status != probe.StatusQueued {
			t.Fatalf("trigger = %d %s", code, body)
		}
		return trig.Probe
	}
	mine, theirs := probeOn(org.ID), probeOn(other.ID)
	if code, body := e.doRaw(t, "DELETE", fmt.Sprintf("/api/v1/hosts/%s?organization_id=%d", ip, org.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("remove the host = %d %s", code, body)
	}
	var got wiring.ProbeView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/%d", mine.ID), nil, &got); code != http.StatusOK || got.Status != probe.StatusFailed ||
		!strings.Contains(got.Error, "left the organization") {
		t.Fatalf("the probe on the leaving host = %d %+v, want failed", code, got)
	}
	entries := e.entries(t, org.ID, journal.KindProbe, mine.ID)
	if last := entries[len(entries)-1].Entry; last.Op != journal.OpFinished || last.Detail["cause"] != "host.left" || last.Actor != admin {
		t.Fatalf("probe journal = %+v, want finished (host.left) by the operator", last)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/%d", theirs.ID), nil, &got); code != http.StatusOK || got.Status != probe.StatusQueued {
		t.Fatalf("the other organization's probe = %d %+v, want still queued", code, got)
	}
}

// TestFindingAssetRefsAreEditable: 漏洞的受影响目标在更新时可改 (经入组织闸门), 流水记下改动; 命中排除规则的引用略过并说明.
func TestFindingAssetRefsAreEditable(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "finding-refs")
	n := time.Now().UnixNano()
	first, second, blocked := fmt.Sprintf("a-%d.refs.test", n), fmt.Sprintf("b-%d.refs.test", n), fmt.Sprintf("c-%d.blocked.test", n)
	if code := e.do(t, "POST", "/api/v1/exclusions", map[string]any{"organization_id": org.ID, "kind": "domain", "pattern": blocked, "reason": "out of scope"}, nil); code != http.StatusCreated {
		t.Fatalf("create exclusion = %d", code)
	}
	var f wiring.FindingView
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{"organization_id": org.ID, "title": "Editable refs", "severity": "low", "category": "injection",
		"asset_refs": []string{"https://" + first + "/"}}, &f); code != http.StatusCreated || len(f.AssetIDs) != 1 {
		t.Fatalf("create finding = %d %+v", code, f)
	}
	var updated struct {
		wiring.FindingView
		Skipped []struct {
			Ref    string `json:"ref"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	if code, body := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/findings/%d", f.ID), map[string]any{"asset_refs": []string{"https://" + second + "/", "https://" + blocked + "/"}}, &updated); code != http.StatusOK {
		t.Fatalf("update refs = %d %s", code, body)
	}
	if len(updated.Assets) != 1 || !strings.HasPrefix(updated.Assets[0].Label, second) || len(updated.Skipped) != 1 || updated.Skipped[0].Reason != "excluded" {
		t.Fatalf("updated finding = %+v, want only %s with the excluded ref skipped", updated, second)
	}
	if got := e.entries(t, org.ID, journal.KindFinding, f.ID); !slices.Contains(ops(got), "updated") {
		t.Fatalf("finding journal = %v, want updated", ops(got))
	}
}

// TestOrganizationDeletionPreviewAndOwnership: 删除预览报的就是删除做的: 计数与组织删除条目的 detail.counts 相同, 也是删除前后库里
// 少掉的 (资源, 漏洞, 路径, 主机条目, 排除规则, 探针设置, 在途探针, 组织的网桥) 与取消, 释放的; 点名的平面与节点变为无主, 借用它的
// 资源作跳的全局网桥留着而资源没了. 删除组织撤销归属而不销毁事实: 平面无主, 节点, 主机与资产留着, 在途测绘取消, 组织删除之后的反应
// (工作空间, 浏览器容器, 复用链) 跑完.
func TestOrganizationDeletionPreviewAndOwnership(t *testing.T) {
	e := newE2E(t)
	onlinePublicNode(t, e)
	clearNodeQueue(t, e)
	ctx := context.Background()
	org := e.org(t, "doomed")
	var plane asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{"organization_id": org.ID, "slug": fmt.Sprintf("doomed-%d", time.Now().UnixNano()), "name": "Doomed",
		"cidr": "10.67.0.0/16"}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	n, _ := createNodeIn(t, e, fmt.Sprintf("doomed-node-%d", time.Now().UnixNano()), plane.ID)
	var regs struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{{"target": "10.67.0.9"}}}, &regs); code != http.StatusOK ||
		regs.Items[0].Survey == nil || regs.Items[0].Host == nil {
		t.Fatalf("register = %d %+v", code, regs)
	}
	hostID, surveyID := regs.Items[0].Host.ID, regs.Items[0].Survey.ID
	if code := e.do(t, "POST", "/api/v1/assets", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "ip": "10.67.0.9", "port": 22}, nil); code != http.StatusCreated {
		t.Fatalf("record asset = %d", code)
	}
	// 组织的成果: 一条 SSH 资源与它的在途探针, 一个漏洞, 一条路径, 探针设置覆盖; 一条全局网桥借这条资源作跳.
	ip := fmt.Sprintf("198.18.%d.%d", 1+time.Now().UnixNano()/1000%200, 1+time.Now().UnixNano()%200)
	h := e.member(t, org.ID, 0, ip)
	var resource wiring.ResourceView
	if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID, "kind": "ssh", "host_id": h.ID, "address": ip + ":22", "username": "root", "password": "pw-doomed",
	}, &resource); code != http.StatusCreated {
		t.Fatalf("create resource = %d %s", code, body)
	}
	if code, body := e.doRaw(t, "POST", "/api/v1/probes", map[string]any{"resource_id": resource.ID}, nil); code != http.StatusCreated {
		t.Fatalf("trigger = %d %s", code, body)
	}
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{"organization_id": org.ID, "title": "Doomed finding", "severity": "low", "category": "injection"}, nil); code != http.StatusCreated {
		t.Fatalf("create finding = %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/paths", map[string]any{"organization_id": org.ID, "url": "https://" + ip + "/login"}, nil); code != http.StatusCreated {
		t.Fatalf("create path = %d", code)
	}
	if code, body := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), map[string]any{"auto_probe": false, "auto_survey_scope": "public"}, nil); code != http.StatusOK {
		t.Fatalf("save probe settings = %d %s", code, body)
	}
	var global bridge.Bridge
	if code, body := e.doRaw(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": 0, "name": fmt.Sprintf("borrow-%d", org.ID),
		"hops": []map[string]any{{"kind": "resource", "resource_id": resource.ID}}}, &global); code != http.StatusCreated {
		t.Fatalf("create the borrowing global bridge = %d %s", code, body)
	}
	t.Cleanup(func() { _, _ = e.db.ExecContext(context.Background(), `DELETE FROM bridges WHERE id = $1`, global.ID) })
	if code, body := e.doRaw(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": "doomed-egress",
		"hops": []map[string]any{{"kind": "proxy", "proxy_url": "http://198.51.100.20:8080"}}}, nil); code != http.StatusCreated {
		t.Fatalf("create the organization's bridge = %d %s", code, body)
	}
	e.settle(t)

	var preview struct {
		Organization organization.Organization `json:"organization"`
		Counts       map[string]int64          `json:"counts"`
		Items        struct {
			OwnerlessNetworks        []asset.OwnerlessNetwork `json:"ownerless_networks"`
			OwnerlessNodes           []node.Ref               `json:"ownerless_nodes"`
			UnavailableGlobalBridges []bridge.BorrowingBridge `json:"unavailable_global_bridges"`
		} `json:"items"`
	}
	if code, body := e.doRaw(t, "GET", fmt.Sprintf("/api/v1/organizations/%d/delete-preview", org.ID), nil, &preview); code != http.StatusOK {
		t.Fatalf("delete preview = %d %s", code, body)
	}
	if preview.Organization.ID != org.ID || len(preview.Items.OwnerlessNetworks) != 1 || preview.Items.OwnerlessNetworks[0].ID != plane.ID ||
		preview.Items.OwnerlessNetworks[0].Hosts != 1 || len(preview.Items.OwnerlessNodes) != 1 || preview.Items.OwnerlessNodes[0].ID != n.ID ||
		len(preview.Items.UnavailableGlobalBridges) != 1 || preview.Items.UnavailableGlobalBridges[0].ID != global.ID {
		t.Fatalf("delete preview = %+v, want the plane, its node and the borrowing global bridge", preview)
	}
	// 删除会删掉, 取消或释放的, 按库里此刻的行数 (删除前后相减就是这些).
	count := func(q string) int64 {
		t.Helper()
		var c int64
		if err := e.db.QueryRowContext(ctx, q, org.ID).Scan(&c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	measure := func() map[string]int64 {
		return map[string]int64{
			"resources":          count(`SELECT count(*) FROM resources WHERE organization_id = $1 AND deleted_at IS NULL`),
			"findings":           count(`SELECT count(*) FROM findings WHERE organization_id = $1 AND deleted_at IS NULL`),
			"paths":              count(`SELECT count(*) FROM paths WHERE organization_id = $1`),
			"memberships":        count(`SELECT count(*) FROM organization_hosts WHERE organization_id = $1`),
			"exclusions":         count(`SELECT count(*) FROM exclusions WHERE organization_id = $1`),
			"probe_settings":     count(`SELECT count(*) FROM probe_settings WHERE organization_id = $1`),
			"probes_cancelled":   count(`SELECT count(*) FROM probes WHERE organization_id = $1 AND status IN ('queued', 'running')`),
			"bridges":            count(`SELECT count(*) FROM bridges WHERE organization_id = $1 AND deleted_at IS NULL`),
			"ownerless_networks": count(`SELECT count(*) FROM networks WHERE organization_id = $1`),
		}
	}
	before := measure()
	for k, v := range before {
		if v == 0 || preview.Counts[k] != v {
			t.Fatalf("preview %s = %d, the database has %d (want a nonzero count)", k, preview.Counts[k], v)
		}
	}
	activeSurveys := func() []int64 {
		t.Helper()
		rows, err := e.db.QueryContext(ctx, `
			SELECT id FROM surveys WHERE status IN ('queued', 'running') AND (organization_id = $1 OR id IN (
				SELECT l.survey_id FROM survey_node_tasks l JOIN node_tasks nt ON nt.id = l.node_task_id
				WHERE nt.network_id = $2 AND nt.status IN ('queued', 'running'))) ORDER BY id`, org.ID, plane.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var ids []int64
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, id)
		}
		return ids
	}
	cancelled := activeSurveys()
	if !slices.Contains(cancelled, surveyID) || preview.Counts["surveys_cancelled"] != int64(len(cancelled)) {
		t.Fatalf("preview surveys_cancelled = %d, in flight now %v", preview.Counts["surveys_cancelled"], cancelled)
	}
	var own []int64
	rows, err := e.db.QueryContext(ctx, `SELECT id FROM surveys WHERE organization_id = $1 ORDER BY id`, org.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		own = append(own, id)
	}
	rows.Close()
	if !slices.Contains(own, surveyID) {
		t.Fatalf("the organization's surveys = %v, want %d among them", own, surveyID)
	}

	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/organizations/%d", org.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete organization = %d", code)
	}
	got := e.entries(t, org.ID, journal.KindOrganization, org.ID)
	if len(got) == 0 || got[len(got)-1].Entry.Op != journal.OpDeleted {
		t.Fatalf("organization journal = %v, want deleted", ops(got))
	}
	recorded := map[string]int64{}
	for k, v := range got[len(got)-1].Entry.Detail["counts"].(map[string]any) {
		recorded[k] = int64(v.(float64))
	}
	if fmt.Sprint(recorded) != fmt.Sprint(preview.Counts) {
		t.Fatalf("deletion counts = %v, the preview gave %v", recorded, preview.Counts)
	}
	for k, v := range measure() {
		if v != 0 {
			t.Fatalf("%d %s left after the deletion (the preview gave %d)", v, k, preview.Counts[k])
		}
	}
	// 组织的测绘随组织删除 (先取消在途的), 别的组织因共用任务而取消的作业留着, 记成失败.
	for _, id := range own {
		if s, err := e.svc.Surveys.Get(ctx, id); !errors.As(err, new(survey.NotFoundError)) {
			t.Fatalf("the organization's survey %d after the deletion = %+v, %v; want it deleted", id, s, err)
		}
	}
	for _, id := range cancelled {
		if slices.Contains(own, id) {
			continue
		}
		if s, err := e.svc.Surveys.Get(ctx, id); err != nil || s.Status != survey.StatusFailed {
			t.Fatalf("survey %d after the deletion = %+v, %v; want it cancelled", id, s, err)
		}
	}
	if b, err := e.svc.Bridges.Get(ctx, 0, global.ID); err != nil || b.Ready {
		t.Fatalf("the borrowing global bridge after the deletion = %+v, %v; want it kept and not ready", b, err)
	}
	if resources, err := e.svc.Resources.ByIDs(ctx, []int64{resource.ID}); err != nil || len(resources) != 0 {
		t.Fatalf("the hop resource after the deletion = %v, %v; want it gone", resources, err)
	}
	left, err := e.svc.Assets.GetNetwork(ctx, plane.ID)
	if err != nil || left.OrganizationID != nil {
		t.Fatalf("plane after the deletion = %+v, %v; want it kept and ownerless", left, err)
	}
	if got, err := e.svc.Nodes.Get(ctx, n.ID); err != nil || got.Status != node.Active || got.NetworkID != plane.ID {
		t.Fatalf("node after the deletion = %+v, %v; want it kept on the plane", got, err)
	}
	if hs, err := e.svc.Assets.Hosts(ctx, []int64{hostID}); err != nil || len(hs) != 1 {
		t.Fatalf("host after the deletion = %+v, %v; want it kept", hs, err)
	}
	if count, err := e.svc.Assets.CountAssets(ctx, []int64{hostID}); err != nil || count != 1 {
		t.Fatalf("assets after the deletion = %d, %v; want the asset kept", count, err)
	}
	if orgs, err := e.svc.Assets.HostOrganizations(ctx, hostID); err != nil || len(orgs) != 0 {
		t.Fatalf("host memberships after the deletion = %v, %v; want none", orgs, err)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/organizations/%d", org.ID), nil, nil); code != http.StatusNotFound {
		t.Fatalf("get the deleted organization = %d, want 404", code)
	}
}

// nodeNetworksOf 是测试里命令行用的平面端口 (经资产 Service).
type nodeNetworksOf struct{ s *wiring.Services }

func (p nodeNetworksOf) NetworkExists(ctx context.Context, id int64) (bool, error) {
	_, err := p.s.Assets.GetNetwork(ctx, id)
	return err == nil, nil
}

// TestDefaultBridgeFailsClosed: 组织的默认网桥停用后不清 is_default, 生效的默认仍是它, 流量失败关闭 (探针不可达), 不回落到直连或
// 全局默认; 换掉默认之后恢复直连.
func TestDefaultBridgeFailsClosed(t *testing.T) {
	e := newE2E(t)
	onlinePublicNode(t, e)
	org := e.org(t, "fail-closed")
	var b bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": "egress",
		"hops": []map[string]any{{"kind": "proxy", "proxy_url": "http://198.51.100.10:8080"}}, "is_default": true}, &b); code != http.StatusCreated {
		t.Fatalf("create default bridge = %d", code)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", b.ID), map[string]any{"status": "disabled"}, &b); code != http.StatusOK || !b.IsDefault || b.Status != bridge.StatusDisabled {
		t.Fatalf("disable the default = %d %+v, want it disabled and still the default", code, b)
	}
	var eff bridge.EffectiveView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/effective?organization_id=%d", org.ID), nil, &eff); code != http.StatusOK {
		t.Fatalf("effective = %d", code)
	}
	if eff.Effective == nil || eff.Effective.ID != b.ID || eff.Effective.Status != bridge.StatusDisabled {
		t.Fatalf("effective default = %+v, want the disabled bridge %d", eff.Effective, b.ID)
	}
	var resource wiring.ResourceView
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{"organization_id": org.ID, "kind": "openai", "address": "https://api.openai.example", "password": "sk-closed"}, &resource); code != http.StatusCreated {
		t.Fatalf("create resource = %d", code)
	}
	var plan bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", resource.ID), nil, &plan); code != http.StatusOK || plan.Reachable || plan.Mode == "direct" {
		t.Fatalf("route behind a disabled default = %d %+v, want unreachable (fail closed), not direct", code, plan)
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": resource.ID}, nil); code != http.StatusBadRequest {
		t.Fatalf("trigger behind a disabled default = %d, want 400", code)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", b.ID), map[string]any{"is_default": false}, nil); code != http.StatusOK {
		t.Fatalf("clear the default = %d", code)
	}
	e.settle(t)
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", resource.ID), nil, &plan); code != http.StatusOK || !plan.Reachable || plan.Mode != "direct" {
		t.Fatalf("route without a default = %d %+v, want direct", code, plan)
	}
}

// TestNetworkMergeCollapsesDuplicateResourcesAndEveryParticipantJournals: 同一台机器在两个私网上各记了一次, 两条资源归并后身份相同
// 时并成编号小的那条 (子资源, 可达路由, 网桥的资源跳跟着走, 被并掉的记 deleted {merged_into}); 节点与测绘作业的改绑各记各的流水,
// 节点的条目不让 "换平面" 的反应以为它换了平面.
func TestNetworkMergeCollapsesDuplicateResourcesAndEveryParticipantJournals(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "MergeResources")
	tag := time.Now().UnixNano() / 1000 % 100000
	plane := func(slug string) asset.Network {
		var n asset.Network
		if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
			"organization_id": org.ID, "slug": fmt.Sprintf("%s-%d", slug, tag), "name": slug, "cidr": "10.79.0.0/16",
		}, &n); code != http.StatusCreated {
			t.Fatalf("create network %s = %d", slug, code)
		}
		return n
	}
	src, dst := plane("lan"), plane("corp")
	srcHost, dstHost := e.member(t, org.ID, src.ID, "10.79.0.5"), e.member(t, org.ID, dst.ID, "10.79.0.5")
	resource := func(hostID int64, username string) wiring.ResourceView {
		t.Helper()
		var c wiring.ResourceView
		if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
			"organization_id": org.ID, "kind": "ssh", "host_id": hostID, "address": "10.79.0.5:22", "username": username, "password": "same-secret",
		}, &c); code != http.StatusCreated {
			t.Fatalf("create resource = %d %s", code, body)
		}
		return c
	}
	if code, body := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/organizations/%d/probe-settings", org.ID), map[string]any{"auto_probe": false, "auto_survey_scope": "all"}, nil); code != http.StatusOK {
		t.Fatalf("save probe settings = %d %s", code, body)
	}
	keep, drop, child := resource(srcHost.ID, "root"), resource(dstHost.ID, "root"), resource(dstHost.ID, "deploy")
	if _, err := e.db.ExecContext(ctx, `UPDATE resources SET source_resource_id = $2 WHERE id = $1`, child.ID, drop.ID); err != nil {
		t.Fatal(err)
	}
	var via bridge.Bridge
	if code, body := e.doRaw(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": fmt.Sprintf("via-%d", tag),
		"hops": []map[string]any{{"kind": "resource", "resource_id": drop.ID}}}, &via); code != http.StatusCreated {
		t.Fatalf("create the bridge = %d %s", code, body)
	}
	if code, body := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", child.ID), map[string]any{"via_bridge_id": via.ID}, nil); code != http.StatusOK {
		t.Fatalf("pin a copy of the bridge's chain = %d %s", code, body)
	}
	n, _ := createNodeIn(t, e, fmt.Sprintf("merge-node-%d", tag), src.ID)
	reg, err := e.svc.Surveys.Create(ctx, admin, survey.RegisterInput{
		OrganizationID: org.ID, NetworkID: src.ID, RegisterItem: survey.RegisterItem{Target: "10.79.0.5"},
	})
	if err != nil || reg.Survey == nil {
		t.Fatalf("survey on the source plane = %+v, %v", reg, err)
	}

	if code, body := e.doRaw(t, "POST", "/api/v1/networks/merge", map[string]any{"source_network_id": src.ID, "target_network_id": dst.ID}, nil); code != http.StatusOK {
		t.Fatalf("merge = %d %s", code, body)
	}

	var got wiring.ResourceView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", drop.ID), nil, nil); code != http.StatusNotFound {
		t.Fatalf("the duplicate resource after the merge = %d, want 404", code)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", keep.ID), nil, &got); code != http.StatusOK || got.HostID == nil || *got.HostID != dstHost.ID {
		t.Fatalf("the surviving resource = %d %+v, want it on host %d", code, got.Resource, dstHost.ID)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", child.ID), nil, &got); code != http.StatusOK || got.SourceResourceID == nil || *got.SourceResourceID != keep.ID ||
		len(got.Route) != 1 || got.Route[0].ResourceID != keep.ID {
		t.Fatalf("the child resource = %d %+v route %+v, want its source and its route through the survivor %d", code, got.Resource, got.Route, keep.ID)
	}
	last := func(kind journal.Kind, orgID, id int64) journal.Entry {
		t.Helper()
		entries := e.entries(t, orgID, kind, id)
		if len(entries) == 0 {
			t.Fatalf("no %s journal for %d", kind, id)
		}
		return entries[len(entries)-1].Entry
	}
	if l := last(journal.KindResource, org.ID, drop.ID); l.Op != journal.OpDeleted || detailInt(l.Detail, "merged_into") != keep.ID || l.Actor != admin {
		t.Fatalf("journal of the duplicate = %+v, want deleted {merged_into: %d}", l, keep.ID)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", via.ID), nil, &via); code != http.StatusOK || len(via.Hops) != 1 || via.Hops[0].ResourceID != keep.ID {
		t.Fatalf("the bridge after the merge = %d %+v, want its hop on resource %d", code, via.Hops, keep.ID)
	}
	if l := last(journal.KindBridge, org.ID, via.ID); l.Op != journal.OpUpdated || l.Detail["route_changed"] != true || l.Detail["cause"] != "merge" {
		t.Fatalf("journal of the bridge = %+v, want updated {route_changed, cause: merge}", l)
	}

	l := last(journal.KindNode, 0, n.ID)
	merged, _ := l.Detail["merged"].(map[string]any)
	if _, moved := l.Detail["network_id"]; l.Op != journal.OpUpdated || l.Actor != admin || moved || detailInt(merged, "from") != src.ID || detailInt(merged, "to") != dst.ID {
		t.Fatalf("journal of the node = %+v, want updated {fields: [network_id], merged: {from, to}} by the operator", l)
	}
	if l := last(journal.KindSurvey, org.ID, reg.Survey.ID); l.Op != journal.OpUpdated || detailInt(l.Detail, "merged_from") != srcHost.ID {
		t.Fatalf("journal of the survey = %+v, want updated {merged_from: %d}", l, srcHost.ID)
	}
}

// detailInt 读流水 detail 里的一个编号 (JSON 解出的数字是 float64).
func detailInt(d map[string]any, key string) int64 {
	f, _ := d[key].(float64)
	return int64(f)
}
