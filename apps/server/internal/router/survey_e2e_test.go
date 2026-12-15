package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// fakeNode 是进程内的节点: 经 Service 的节点接口领取任务并回报结果, 不经 HTTP.
type fakeNode struct {
	t   *testing.T
	svc *survey.Service
	id  int64
}

func newFakeNode(t *testing.T, e *e2e, name string) *fakeNode {
	t.Helper()
	var id int64
	token := fmt.Sprintf("%064x", time.Now().UnixNano())
	if err := e.db.QueryRowContext(context.Background(),
		`INSERT INTO nodes (name, token_hash) VALUES ($1, $2) RETURNING id`, name, token).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = e.db.ExecContext(context.Background(), `DELETE FROM nodes WHERE id = $1`, id) })
	return &fakeNode{t: t, svc: e.svc.Surveys, id: id}
}

// claim 领取全部排队中的任务, 按键索引.
func (n *fakeNode) claim() map[string]survey.Task {
	n.t.Helper()
	tasks, err := n.svc.Claim(context.Background(), n.id, 1, 50)
	if err != nil {
		n.t.Fatalf("claim: %v", err)
	}
	out := map[string]survey.Task{}
	for _, t := range tasks {
		out[t.Key] = t
	}
	return out
}

func obs(fields map[string]any) json.RawMessage {
	raw, _ := json.Marshal(fields)
	return raw
}

// TestSurveyEndToEndWithFakeNode 走一遍主机登记, 域名与 IP 任务编排, 派生溯源与防环自动测绘:
// 域名任务回报站点与派生主机 (DNS IP, CNAME, 证书同根域子域及异根域域名), CDN IP 不扫描不入组织, 新建同根域子域与源站 IP
// 记录派生方法/来源主机/来源测绘并自动派生后续测绘作业; 重复发现已有主机不再派生新作业; 租约续约, 过期接管, 重试失败与级联移出组织.
func TestSurveyEndToEndWithFakeNode(t *testing.T) {
	ctx := context.Background()
	n := time.Now().UnixNano()
	domain := fmt.Sprintf("www.survey-%d.test", n)
	subDomain := fmt.Sprintf("static.survey-%d.test", n)
	otherDomain := fmt.Sprintf("shared.other-%d.test", n)
	cdnName := fmt.Sprintf("edge-%d.cdn.test", n)
	// 主机按地址全局唯一, 各包测试并行共用测试库: 随机地址取 .101 以上, 避开别处写死的 .100 以内文档地址.
	ip1 := fmt.Sprintf("203.0.113.%d", n%150+101)
	edgeIP := fmt.Sprintf("198.51.100.%d", n%150+101)
	ip2 := fmt.Sprintf("192.0.2.%d", n%150+101)
	ip3 := fmt.Sprintf("192.0.2.%d", (n+1)%150+101)
	e := newE2EWith(t, e2eOptions{infra: func(in *wiring.Infra) {
		in.CDN = func(a netip.Addr) (string, string) {
			if a.String() == edgeIP {
				return asset.CDNKindCDN, "cloudflare"
			}
			return "", ""
		}
	}})
	clearNodeQueue(t, e)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'ip' IN ($1, $2, $3, $4) OR payload->>'domain' IN ($5, $6, $7, $8)`,
			ip1, edgeIP, ip2, ip3, domain, subDomain, otherDomain, cdnName)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2, $3, $4, $5, $6, $7, $8)`,
			domain, subDomain, otherDomain, cdnName, ip1, edgeIP, ip2, ip3)
	})
	orgA, orgB := e.org(t, "Survey-A"), e.org(t, "Survey-B")
	node := newFakeNode(t, e, fmt.Sprintf("node-%d", n))

	// 1. Registering a URL adds its host to orgA and queues a domain task with port 8443.
	regs := e.register(t, orgA.ID, map[string]any{"target": "https://" + strings.ToUpper(domain) + ":8443/login"})
	if len(regs) != 1 || regs[0].Host == nil {
		t.Fatalf("registration = %+v, want one registered host", regs)
	}
	reg := regs[0]
	if reg.Host.Key != domain || reg.Host.Membership == nil || reg.Host.Membership.Source != asset.SourceRegistered || reg.Survey == nil ||
		reg.Survey.Status != survey.StatusQueued || reg.Survey.Port == nil || *reg.Survey.Port != 8443 || reg.Host.Survey == nil {
		t.Fatalf("registration = %+v, want %s registered with a queued survey probing 8443", reg, domain)
	}
	jobID := reg.Survey.ID
	if again := e.register(t, orgA.ID, map[string]any{"target": domain}); len(again) != 1 || !again[0].AlreadyRegistered || again[0].Survey != nil {
		t.Fatalf("registering again = %+v, want already registered and no survey", again)
	}

	// 2. Claim the domain task: observations for another hostname are refused; completing reports sites + derived hosts.
	tasks := node.claim()
	domTask, ok := tasks[fmt.Sprintf("domain:%s:8443", domain)]
	if len(tasks) != 1 || !ok || domTask.Kind != nodeapi.KindDomain || domTask.Payload.Domain != domain || domTask.Payload.Port != 8443 {
		t.Fatalf("claimed %v, want domain:%s:8443", keys(tasks), domain)
	}
	if err := node.svc.Ingest(ctx, node.id, domTask.ID, nodeapi.Batch{
		Observations: []json.RawMessage{obs(map[string]any{"hostname": otherDomain, "port": 443})},
	}); err == nil {
		t.Fatal("a domain task observation for another hostname must be refused")
	}
	if err := node.svc.Complete(ctx, node.id, domTask.ID, nodeapi.Result{
		Observations: []json.RawMessage{
			obs(map[string]any{"ip": edgeIP, "hostname": domain, "port": 443, "protocol": "https", "security": "tls", "http_title": "Edge"}),
			obs(map[string]any{"ip": ip1, "hostname": domain, "port": 80, "protocol": "http"}),
			obs(map[string]any{"ip": ip1, "hostname": domain, "port": 8443, "protocol": "https", "security": "tls"}),
		},
		Hosts: []nodeapi.DerivedHost{
			{Target: ip1, Method: nodeapi.MethodDNS, Relation: "a"},
			{Target: edgeIP, Method: nodeapi.MethodDNS, Relation: "a"},
			{Target: cdnName, Method: nodeapi.MethodCNAME, Relation: "cname"},
			{Target: subDomain, Method: nodeapi.MethodCert, Relation: "cert"},
			{Target: otherDomain, Method: nodeapi.MethodCert, Relation: "cert"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Verify domain survey settled with accurate summary and provenance recorded on newly derived hosts.
	domJob, domTasks := e.do2Survey(t, jobID)
	if domJob.Status != survey.StatusSucceeded || len(domTasks) != 1 || domJob.Summary.IPs == nil || *domJob.Summary.IPs != 2 ||
		domJob.Summary.CDNIPs == nil || *domJob.Summary.CDNIPs != 1 || domJob.Summary.Derived != 2 || domJob.Summary.Assets != 3 {
		t.Fatalf("domain survey = %+v (%d tasks), want succeeded with 2 IPs (1 CDN), 2 derived surveys and 3 site assets", domJob, len(domTasks))
	}
	if _, err := e.svc.Assets.HostByKey(ctx, otherDomain); err == nil {
		t.Fatalf("unrelated certificate SAN %s must not be registered", otherDomain)
	}
	ip1Host, err := e.svc.Assets.HostByKey(ctx, ip1)
	if err != nil || ip1Host.SourceMethod != nodeapi.MethodDNS || ip1Host.SourceHost != domain || ip1Host.SourceSurveyID == nil || *ip1Host.SourceSurveyID != jobID {
		t.Fatalf("ip1 provenance = %+v, %v; want DNS <- %s (survey %d)", ip1Host, err, domain, jobID)
	}
	subHost, err := e.svc.Assets.HostByKey(ctx, subDomain)
	if err != nil || subHost.SourceMethod != nodeapi.MethodCert || subHost.SourceHost != domain || subHost.SourceSurveyID == nil || *subHost.SourceSurveyID != jobID {
		t.Fatalf("subDomain provenance = %+v, %v; want cert <- %s (survey %d)", subHost, err, domain, jobID)
	}
	cdnHost, err := e.svc.Assets.HostByKey(ctx, cdnName)
	if err != nil || cdnHost.SourceMethod != nodeapi.MethodCNAME || cdnHost.SourceHost != domain {
		t.Fatalf("cdnName provenance = %+v, %v; want CNAME <- %s", cdnHost, err, domain)
	}

	// The refused batch reports nothing; the completion is one survey.batch signal for orgA on the domain: its 3 new sites and the two
	// hosts that joined orgA with their derived surveys (not the CDN IP, the CNAME or the unrelated SAN).
	e.settle(t)
	batches := e.batchesOf(t, orgA.ID, domTask.ID)
	if len(batches) != 1 || batches[0].NodeID != hook.NodeID("host", reg.Host.ID) {
		t.Fatalf("survey.batch signals of the domain task = %+v, want one on %s", batches, domain)
	}
	report := batches[0].Report
	newSites := 0
	for _, a := range report.Assets {
		if a.Created && a.Kind == asset.KindSite && strings.HasPrefix(a.Label, domain+":") {
			newSites++
		}
	}
	joined := map[string]reportHost{}
	for _, h := range report.Hosts {
		joined[h.Host] = h
	}
	if !slices.Equal(report.Surveys, []int64{jobID}) || report.Observations != 3 || report.Derived != 5 || len(report.Assets) != 3 || newSites != 3 ||
		len(joined) != 2 || joined[ip1].NodeID != hook.NodeID("host", ip1Host.ID) || joined[ip1].Method != nodeapi.MethodDNS || joined[ip1].SurveyID == 0 ||
		joined[subDomain].NodeID != hook.NodeID("host", subHost.ID) || joined[subDomain].Method != nodeapi.MethodCert || joined[subDomain].SurveyID == 0 {
		t.Fatalf("domain task report = %+v, want 3 new sites and ip1 and %s joining orgA with their surveys", report, subDomain)
	}

	// 3. Only non-CDN ip1 and same-apex subDomain auto-spawn derived tasks; edgeIP and cdnName do not.
	tasks = node.claim()
	scan, subProbe := tasks["ip:"+ip1], tasks["domain:"+subDomain]
	if len(tasks) != 2 || scan.ID == 0 || subProbe.ID == 0 {
		t.Fatalf("claimed derived tasks %v, want ip:%s and domain:%s", keys(tasks), ip1, subDomain)
	}
	if _, ok := tasks["ip:"+edgeIP]; ok {
		t.Fatal("the CDN IP must not be port-scanned")
	}

	// Stream endpoint observations on ip1, check lease renewal and validation, and verify loop prevention on completion.
	ip1HTTP := obs(map[string]any{"ip": ip1, "port": 80, "protocol": "http", "http_status_code": 200, "http_headers": "Server: nginx"})
	if err := node.svc.Ingest(ctx, node.id, scan.ID, nodeapi.Batch{
		Observations: []json.RawMessage{ip1HTTP},
		Progress:     json.RawMessage(`{"ports_done": 30000, "ports_total": 65535}`),
	}); err != nil {
		t.Fatal(err)
	}
	// A progress-only batch and the node resending the same observations change nothing, so they report nothing.
	if err := node.svc.Ingest(ctx, node.id, scan.ID, nodeapi.Batch{Progress: json.RawMessage(`{"ports_done": 40000, "ports_total": 65535}`)}); err != nil {
		t.Fatal(err)
	}
	if err := node.svc.Ingest(ctx, node.id, scan.ID, nodeapi.Batch{
		Observations: []json.RawMessage{ip1HTTP},
		Progress:     json.RawMessage(`{"ports_done": 50000, "ports_total": 65535}`),
	}); err != nil {
		t.Fatal(err)
	}
	// The ip1 scan is derived: its reports are journaled (depth 1) without a survey.batch for the planner.
	e.settle(t)
	if got := e.batchesOf(t, orgA.ID, scan.ID); len(got) != 0 {
		t.Fatalf("the derived ip1 scan signalled survey.batch %+v, want only its end", got)
	}
	reports := e.reportedOf(t, orgA.ID, joined[ip1].SurveyID)
	if len(reports) != 1 || reports[0].Depth != 1 {
		t.Fatalf("survey.reported of the ip1 scan = %+v, want only the first batch at depth 1", reports)
	}
	if first := reports[0]; len(first.Assets) != 1 || first.Assets[0].Label != ip1+":80" || !first.Assets[0].Created || first.Observations != 1 ||
		string(first.Progress) != `{"ports_done":30000,"ports_total":65535}` {
		t.Fatalf("ip1 batch report = %+v, want the new endpoint %s:80 with the progress", first, ip1)
	}
	if err := node.svc.Ingest(ctx, node.id, scan.ID, nodeapi.Batch{Observations: []json.RawMessage{obs(map[string]any{"ip": ip2, "port": 80})}}); err == nil {
		t.Fatal("an observation for another IP must be refused")
	}
	renewed, err := node.svc.Renew(ctx, node.id, scan.ID, json.RawMessage(`{"ports_done": 65535}`))
	if err != nil || renewed.LeaseExpiresAt == nil || time.Until(*renewed.LeaseExpiresAt) < 50*time.Second {
		t.Fatalf("renew = %+v, %v; want a fresh lease", renewed, err)
	}
	if err := node.svc.Complete(ctx, 999999, scan.ID, nodeapi.Result{}); !errors.As(err, new(survey.LeaseLostError)) {
		t.Fatalf("completing a task leased to another node = %v, want LeaseLostError", err)
	}
	if err := node.svc.Complete(ctx, node.id, scan.ID, nodeapi.Result{
		Observations: []json.RawMessage{
			obs(map[string]any{"ip": ip1, "port": 22, "protocol": "ssh", "raw_banner": "SSH-2.0-OpenSSH_9.6"}),
			obs(map[string]any{"ip": ip1, "port": 443, "protocol": "https", "security": "tls"}),
		},
		// Re-reporting existing domain & subDomain from ip1's certificate must NOT spawn new surveys!
		Hosts: []nodeapi.DerivedHost{
			{Target: domain, Method: nodeapi.MethodCert, Relation: "cert"},
			{Target: subDomain, Method: nodeapi.MethodCert, Relation: "cert"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := node.svc.Complete(ctx, node.id, subProbe.ID, nodeapi.Result{
		Observations: []json.RawMessage{
			obs(map[string]any{"ip": ip1, "hostname": subDomain, "port": 443, "protocol": "https", "security": "tls", "http_title": "Static"}),
		},
		// Re-reporting existing ip1 from subDomain's DNS must NOT spawn new surveys!
		Hosts: []nodeapi.DerivedHost{
			{Target: ip1, Method: nodeapi.MethodDNS, Relation: "a"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if extra := node.claim(); len(extra) != 0 {
		t.Fatalf("expected zero further derived tasks (loop guard), got %v", keys(extra))
	}
	// The scan's completion reports its 2 new endpoints and the 2 re-reported hosts, none joining.
	e.settle(t)
	reports = e.reportedOf(t, orgA.ID, joined[ip1].SurveyID)
	if done := reports[len(reports)-1]; len(reports) != 2 || done.Derived != 2 || len(done.Hosts) != 0 || len(done.Assets) != 2 ||
		!done.Assets[0].Created || !done.Assets[1].Created {
		t.Fatalf("ip1 completion report = %+v (%d reports), want 2 new endpoints and 2 hosts already in orgA", done, len(reports))
	}

	// 4. The finished survey of orgA's domain signals host.surveyed; the derived hosts reach Motive as projections.
	e.settle(t)
	domainNode := fmt.Sprintf("ocellus:host:%d", reg.Host.ID)
	// The derived hosts' own surveys signal too; exactly one signal names the domain.
	var domainSignals []motiveSignal
	for _, sig := range e.signalsOf(orgA.ID, "host.surveyed") {
		if sig.NodeID == domainNode {
			domainSignals = append(domainSignals, sig)
		}
	}
	if len(domainSignals) != 1 || !strings.Contains(domainSignals[0].Content, domain) {
		t.Fatalf("host.surveyed signals of A for the domain = %+v, want one for %s", domainSignals, domain)
	}
	for _, id := range []int64{ip1Host.ID, subHost.ID} {
		want := fmt.Sprintf("ocellus:host:%d", id)
		if !slices.ContainsFunc(e.projected(orgA.ID), func(it motiveItem) bool { return it.NodeID == want && it.Op != "delete" }) {
			t.Fatalf("Motive projection of A lacks the derived host %s", want)
		}
	}

	var hostsA struct {
		Items []wiring.HostView `json:"items"`
	}
	e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d", orgA.ID), nil, &hostsA)
	byKey := map[string]wiring.HostView{}
	for _, h := range hostsA.Items {
		byKey[h.Key] = h
	}
	if len(hostsA.Items) != 3 || byKey[ip1].Membership == nil || byKey[ip1].Membership.Source != asset.SourceDerived || byKey[ip1].ScannedAt == nil ||
		byKey[subDomain].Membership == nil || byKey[subDomain].Membership.Source != asset.SourceDerived || byKey[subDomain].ProbedAt == nil ||
		byKey[domain].ProbedAt == nil || byKey[domain].Survey == nil || byKey[domain].Survey.Status != survey.StatusSucceeded {
		t.Fatalf("hosts of A = %+v, want probed domain, probed derived subDomain and scanned derived IP", hostsA.Items)
	}
	edge, _ := e.svc.Assets.HostByKey(ctx, edgeIP)
	if edge.ScannedAt != nil || edge.CDN != "cloudflare" {
		t.Fatalf("edge host = %+v, want an unscanned cloudflare mark", edge)
	}

	// 5. Never rescan: another organization registering ip1 or domain completes at once without tasks; it is still a finished survey of
	// B's host and signals host.surveyed to B.
	session77 := journal.Session(77, 0, "")
	for _, target := range []string{ip1, domain} {
		r, err := e.svc.Surveys.Register(ctx, session77, survey.RegisterInput{OrganizationID: orgB.ID, RegisterItem: survey.RegisterItem{Target: target}})
		if err != nil || r.AlreadyRegistered || r.Survey == nil || r.Survey.Status != survey.StatusSucceeded || r.Survey.Tasks.Total != 0 {
			t.Fatalf("org B registers %s = %+v, %v; want an immediately completed job", target, r, err)
		}
		if target == ip1 && r.Assets != 3 {
			t.Fatalf("org B sees %d assets on %s, want 3", r.Assets, ip1)
		}
	}
	e.settle(t)
	if got := e.signalsOf(orgB.ID, "host.surveyed"); len(got) != 2 {
		t.Fatalf("host.surveyed signals of B = %+v, want one per reused survey", got)
	}

	// 6. A CDN IP registered explicitly is scanned with a warning naming the provider and records provenance MethodOrigin.
	r, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{OrganizationID: orgB.ID, RegisterItem: survey.RegisterItem{Target: edgeIP, OriginOf: domain}})
	if err != nil || !strings.Contains(r.Warning, "cloudflare") || r.Survey == nil || r.Survey.Tasks.Total != 1 {
		t.Fatalf("registering the CDN IP = %+v, %v; want a warning and an ip scan", r, err)
	}

	// 7. A task failing on all attempts fails the job; motive gets one host.surveyed sync stating why.
	failing, err := e.svc.Surveys.Register(ctx, session77, survey.RegisterInput{OrganizationID: orgB.ID, RegisterItem: survey.RegisterItem{Target: ip2}})
	if err != nil {
		t.Fatal(err)
	}
	for attempt := 1; attempt <= survey.MaxAttempts; attempt++ {
		tasks = node.claim()
		task, ok := tasks["ip:"+ip2]
		if !ok || task.Attempts != attempt {
			t.Fatalf("attempt %d claimed %v", attempt, keys(tasks))
		}
		if err := node.svc.Fail(ctx, node.id, task.ID, "connection refused by the scanner"); err != nil {
			t.Fatal(err)
		}
	}
	got, _ := e.do2Survey(t, failing.Survey.ID)
	if got.Status != survey.StatusFailed || !strings.Contains(got.Error, "connection refused") {
		t.Fatalf("failing job = %+v, want failed with the reason", got)
	}
	e.settle(t)
	ip2Host, _ := e.svc.Assets.HostByKey(ctx, ip2)
	var failedSignal []motiveSignal
	for _, sig := range e.signalsOf(orgB.ID, "host.surveyed") {
		if sig.NodeID == fmt.Sprintf("ocellus:host:%d", ip2Host.ID) {
			failedSignal = append(failedSignal, sig)
		}
	}
	if len(failedSignal) != 1 || !strings.Contains(failedSignal[0].Content, ip2) || failedSignal[0].Actor.SessionID != 77 {
		t.Fatalf("host.surveyed signals of the failing job = %+v, want one about %s on behalf of session 77", failedSignal, ip2)
	}
	if got := ops(e.entries(t, orgB.ID, journal.KindSurvey, failing.Survey.ID)); !slices.Contains(got, "finished") {
		t.Fatalf("journal of the failing survey = %v, want it finished", got)
	}
	if h, _ := e.svc.Assets.HostByKey(ctx, ip2); h.ScannedAt != nil {
		t.Fatal("an interrupted scan must not count as done")
	}

	// 8. An expired lease returns the task to the queue: another node reclaims it on attempt 2, and the first node gets LeaseLostError.
	if _, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{OrganizationID: orgB.ID, RegisterItem: survey.RegisterItem{Target: ip3}}); err != nil {
		t.Fatal(err)
	}
	first := node.claim()["ip:"+ip3]
	if _, err := e.db.ExecContext(ctx, `UPDATE node_tasks SET lease_expires_at = now() - interval '1 second' WHERE id = $1`, first.ID); err != nil {
		t.Fatal(err)
	}
	// 领取至多每 2 秒处理一次过期租约, 刚领过一次: 直接处理
	if err := e.svc.Surveys.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	other := newFakeNode(t, e, fmt.Sprintf("node-b-%d", n))
	second, ok := other.claim()["ip:"+ip3]
	if !ok || second.ID != first.ID || second.Attempts != 2 {
		t.Fatalf("after expiry the other node claimed %+v, want the same task on its second attempt", second)
	}
	if err := node.svc.Complete(ctx, node.id, first.ID, nodeapi.Result{}); !errors.As(err, new(survey.LeaseLostError)) {
		t.Fatalf("the first node completing an expired task = %v, want LeaseLostError", err)
	}
	if err := other.svc.Complete(ctx, other.id, second.ID, nodeapi.Result{}); err != nil {
		t.Fatal(err)
	}
	if h, _ := e.svc.Assets.HostByKey(ctx, ip3); h.ScannedAt == nil {
		t.Fatal("completed scan not recorded")
	}

	// 9. Removing the domain from A's hosts transitively removes derived subDomain and ip1; global hosts and assets remain.
	var removed struct {
		Removed []string `json:"removed"`
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/hosts/%s?organization_id=%d", domain, orgA.ID), nil, &removed); code != http.StatusOK {
		t.Fatalf("remove status = %d", code)
	}
	slices.Sort(removed.Removed)
	wantRemoved := []string{domain, ip1, subDomain}
	slices.Sort(wantRemoved)
	if !slices.Equal(removed.Removed, wantRemoved) {
		t.Fatalf("removed %q, want %q", removed.Removed, wantRemoved)
	}
	if count, _ := e.svc.Assets.CountAssets(ctx, []int64{reg.Host.ID}); count != 3 {
		t.Fatalf("the domain has %d assets after leaving the organization, want its 3 sites kept", count)
	}
	e.settle(t)
	for _, id := range []int64{reg.Host.ID, ip1Host.ID, subHost.ID} {
		if got := ops(e.entries(t, orgA.ID, journal.KindHost, id)); !slices.Contains(got, "left") {
			t.Fatalf("journal of host %d in A = %v, want it left", id, got)
		}
		want, lastOp := fmt.Sprintf("ocellus:host:%d", id), ""
		for _, it := range e.projected(orgA.ID) {
			if it.NodeID == want {
				lastOp = it.Op
			}
		}
		if lastOp != "delete" {
			t.Fatalf("the last Motive projection of %s in A is %q, want its stub deleted", want, lastOp)
		}
	}
}

// TestStandaloneSurveyWithoutOrganization 验证不绑定任何组织的独立测绘创建 (POST /api/v1/surveys):
// 自动在全局主机库建主机但不产生任何 scopes 关联, 派生出的新主机同样保持无组织状态并自动创建子测绘作业, 全程不触发图谱同步.
func TestStandaloneSurveyWithoutOrganization(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	n := time.Now().UnixNano()
	domain := fmt.Sprintf("standalone-%d.test", n)
	ip := fmt.Sprintf("198.18.%d.%d", n%200+1, (n/200)%200+1)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'domain' = $1 OR payload->>'ip' = $2`, domain, ip)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2)`, domain, ip)
	})
	org := e.org(t, "Unrelated-Org")
	node := newFakeNode(t, e, fmt.Sprintf("standalone-node-%d", n))

	var created struct {
		Items []hostRegistration `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/surveys", map[string]any{
		"items": []map[string]any{{"target": domain, "remark": "standalone external surface"}},
	}, &created); code != http.StatusOK || len(created.Items) != 1 {
		t.Fatalf("POST /api/v1/surveys = %d %+v", code, created)
	}
	item := created.Items[0]
	if item.Error != "" || item.Host == nil || item.Host.Membership != nil || item.Survey == nil || item.Survey.OrganizationID != 0 {
		t.Fatalf("standalone survey item = %+v, want unbound host and survey with organization_id=0", item)
	}

	tasks := node.claim()
	domTask, ok := tasks["domain:"+domain]
	if !ok {
		t.Fatalf("claimed %v, want domain:%s", keys(tasks), domain)
	}
	if err := node.svc.Complete(ctx, node.id, domTask.ID, nodeapi.Result{
		Observations: []json.RawMessage{
			obs(map[string]any{"ip": ip, "hostname": domain, "port": 443, "protocol": "https", "security": "tls", "http_title": "Standalone"}),
		},
		Hosts: []nodeapi.DerivedHost{{Target: ip, Method: nodeapi.MethodDNS, Relation: "a"}},
	}); err != nil {
		t.Fatal(err)
	}

	tasks = node.claim()
	ipTask, ok := tasks["ip:"+ip]
	if !ok {
		t.Fatalf("claimed %v, want auto-derived ip:%s", keys(tasks), ip)
	}
	if err := node.svc.Complete(ctx, node.id, ipTask.ID, nodeapi.Result{
		Observations: []json.RawMessage{
			obs(map[string]any{"ip": ip, "port": 443, "protocol": "https", "security": "tls"}),
		},
	}); err != nil {
		t.Fatal(err)
	}

	ipHost, err := e.svc.Assets.HostByKey(ctx, ip)
	if err != nil || ipHost.SourceMethod != nodeapi.MethodDNS || ipHost.SourceHost != domain || ipHost.SourceSurveyID == nil || *ipHost.SourceSurveyID != item.Survey.ID {
		t.Fatalf("derived standalone IP = %+v, %v; want DNS <- %s (survey %d)", ipHost, err, domain, item.Survey.ID)
	}
	orgs, err := e.svc.Assets.HostOrganizations(ctx, ipHost.ID)
	if err != nil || len(orgs) != 0 {
		t.Fatalf("standalone derived IP organizations = %v, %v; want none", orgs, err)
	}
	var orgHosts struct {
		Items []wiring.HostView `json:"items"`
	}
	e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d", org.ID), nil, &orgHosts)
	if len(orgHosts.Items) != 0 {
		t.Fatalf("unrelated org hosts = %+v, want empty", orgHosts.Items)
	}
	e.settle(t)
	if got := e.motive(org.ID); len(got) != 0 {
		t.Fatalf("standalone surveys reached the unrelated organization's Motive: %+v", got)
	}
}

// TestSurveyBatchPerOrganization: 三个作业共用一个任务 (两个组织各一个, 一个不绑定组织): 带来改动的一次回报为每个组织记一条
// survey.reported, Motive 各收到一条 survey.batch (列本组织的作业, 以作业发起人的名义); 不绑定组织的作业没有; 拥有主机却没有作业的
// 组织只收到主机的投影; 什么也没带来的完成不报 survey.batch.
func TestSurveyBatchPerOrganization(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	n := time.Now().UnixNano()
	ip := fmt.Sprintf("198.18.%d.%d", (n/7)%200+1, (n/13)%200+1)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'ip' = $1`, ip)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = $1`, ip)
	})
	orgA, orgB, orgC := e.org(t, "Batch-A"), e.org(t, "Batch-B"), e.org(t, "Batch-C")
	node := newFakeNode(t, e, fmt.Sprintf("batch-node-%d", n))

	standalone, err := e.svc.Surveys.Create(ctx, admin, survey.RegisterInput{RegisterItem: survey.RegisterItem{Target: ip}})
	if err != nil {
		t.Fatal(err)
	}
	regA, err := e.svc.Surveys.Register(ctx, journal.Session(61, 0, ""), survey.RegisterInput{OrganizationID: orgA.ID, RegisterItem: survey.RegisterItem{Target: ip}})
	if err != nil || regA.Survey == nil {
		t.Fatalf("org A registers %s = %+v, %v", ip, regA, err)
	}
	regB, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{OrganizationID: orgB.ID, RegisterItem: survey.RegisterItem{Target: ip}})
	if err != nil || regB.Survey == nil {
		t.Fatalf("org B registers %s = %+v, %v", ip, regB, err)
	}
	e.member(t, orgC.ID, 0, ip)
	tasks := node.claim()
	task, ok := tasks["ip:"+ip]
	if len(tasks) != 1 || !ok {
		t.Fatalf("claimed %v, want the one shared ip:%s task", keys(tasks), ip)
	}

	if err := node.svc.Ingest(ctx, node.id, task.ID, nodeapi.Batch{
		Observations: []json.RawMessage{obs(map[string]any{"ip": ip, "port": 22, "protocol": "ssh"})},
	}); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	for _, c := range []struct {
		org, survey int64
		actor       string
	}{{orgA.ID, regA.Survey.ID, "session"}, {orgB.ID, regB.Survey.ID, "user"}} {
		got := e.batchesOf(t, c.org, task.ID)
		if len(got) != 1 || got[0].NodeID != hook.NodeID("host", regA.Host.ID) || got[0].Actor.Kind != c.actor {
			t.Fatalf("survey.batch signals of organization %d = %+v, want one on the host on behalf of a %s", c.org, got, c.actor)
		}
		r := got[0].Report
		if !slices.Equal(r.Surveys, []int64{c.survey}) || len(r.Assets) != 1 || r.Assets[0].Label != ip+":22" || !r.Assets[0].Created {
			t.Fatalf("batch report of organization %d = %+v, want its own survey and the new endpoint %s:22", c.org, r, ip)
		}
		if es := e.entries(t, c.org, journal.KindSurvey, c.survey); !slices.Contains(ops(es), "reported") {
			t.Fatalf("journal of survey %d = %v, want it reported", c.survey, ops(es))
		}
	}
	if got := e.entries(t, 0, journal.KindSurvey, standalone.Survey.ID); slices.Contains(ops(got), "reported") {
		t.Fatalf("the standalone survey was reported: %v", ops(got))
	}
	if got := e.signalsOf(orgC.ID, "survey.batch"); len(got) != 0 {
		t.Fatalf("organization C without a survey got survey.batch %+v", got)
	}
	if !slices.ContainsFunc(e.projected(orgC.ID), func(it motiveItem) bool { return it.NodeID == hook.NodeID("host", regA.Host.ID) && it.Op == "upsert" }) {
		t.Fatalf("organization C lacks the refreshed host stub: %+v", e.projected(orgC.ID))
	}

	if err := node.svc.Complete(ctx, node.id, task.ID, nodeapi.Result{}); err != nil {
		t.Fatal(err)
	}
	e.settle(t)
	for _, org := range []int64{orgA.ID, orgB.ID} {
		if got := e.batchesOf(t, org, task.ID); len(got) != 1 {
			t.Fatalf("an empty completion reported a batch to organization %d: %+v", org, got)
		}
		if got := e.signalsOf(org, "host.surveyed"); len(got) != 1 {
			t.Fatalf("host.surveyed signals of organization %d = %+v, want one", org, got)
		}
	}
}

// batchReport 是 survey.batch 信号带的回报内容.
type batchReport struct {
	TaskID       int64           `json:"task_id"`
	Surveys      []int64         `json:"surveys"`
	Observations int             `json:"observations"`
	Derived      int             `json:"derived"`
	Depth        int             `json:"depth"`
	Assets       []reportAsset   `json:"assets"`
	Hosts        []reportHost    `json:"hosts"`
	Progress     json.RawMessage `json:"progress"`
}

type reportAsset struct {
	Label    string `json:"label"`
	Kind     string `json:"kind"`
	Protocol string `json:"protocol"`
	Created  bool   `json:"created"`
}

type reportHost struct {
	NodeID   string `json:"node_id"`
	Host     string `json:"host"`
	Method   string `json:"method"`
	SurveyID int64  `json:"survey_id"`
}

type batchSignal struct {
	motiveSignal
	Report batchReport
}

// batchesOf 是组织收到的任务 taskID 的 survey.batch 信号 (按投递的顺序).
func (e *e2e) batchesOf(t *testing.T, org, taskID int64) []batchSignal {
	t.Helper()
	var out []batchSignal
	for _, s := range e.signalsOf(org, "survey.batch") {
		var r batchReport
		if err := json.Unmarshal(s.Report, &r); err != nil {
			t.Fatalf("decode survey.batch report %s: %v", s.Report, err)
		}
		if r.TaskID == taskID {
			out = append(out, batchSignal{motiveSignal: s, Report: r})
		}
	}
	return out
}

// reportedOf 是流水里组织的作业 surveyID 的 survey.reported 的 detail (按编号): 只有派生作业的回报不发信号, 从流水读.
func (e *e2e) reportedOf(t *testing.T, org, surveyID int64) []batchReport {
	t.Helper()
	var out []batchReport
	for _, c := range e.entries(t, org, journal.KindSurvey, surveyID) {
		if c.Entry.Op != journal.OpReported {
			continue
		}
		raw, _ := json.Marshal(c.Entry.Detail)
		var r batchReport
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatalf("decode survey.reported detail %s: %v", raw, err)
		}
		out = append(out, r)
	}
	return out
}

func (e *e2e) do2Survey(t *testing.T, id int64) (survey.Survey, []wiring.TaskView) {
	t.Helper()
	var out struct {
		Survey survey.Survey     `json:"survey"`
		Tasks  []wiring.TaskView `json:"tasks"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/surveys/%d", id), nil, &out); code != http.StatusOK {
		t.Fatalf("get survey %d status = %d", id, code)
	}
	return out.Survey, out.Tasks
}

func keys(m map[string]survey.Task) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// register 以控制台用户批量登记主机, 返回各项的结果.
func (e *e2e) register(t *testing.T, organizationID int64, items ...map[string]any) []hostRegistration {
	t.Helper()
	var out struct {
		Items []hostRegistration `json:"items"`
	}
	body := map[string]any{"items": items}
	if organizationID > 0 {
		body["organization_id"] = organizationID
	}
	if code := e.do(t, "POST", "/api/v1/hosts", body, &out); code != http.StatusOK {
		t.Fatalf("register %v status = %d, want 200", items, code)
	}
	return out.Items
}

// TestRegisterHostsInOneBatch 批量登记: 结果按项的顺序一项一个, 坏的项在自己的位置报错而其余照常登记, 已登记项不重复建测绘,
// 不传 organization_id 时独立登记进全局主机库; 请求体不合法时整体 400.
func TestRegisterHostsInOneBatch(t *testing.T) {
	e := newE2E(t)
	n := time.Now().UnixNano()
	domain := fmt.Sprintf("batch-%d.test", n)
	ip1 := fmt.Sprintf("100.64.%d.%d", n%250, n/250%250+1)
	ip2 := fmt.Sprintf("100.65.%d.%d", n%250, n/250%250+1)
	standaloneIP := fmt.Sprintf("100.66.%d.%d", n%250, n/250%250+1)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'ip' IN ($1, $2, $3) OR payload->>'domain' = $4`, ip1, ip2, standaloneIP, domain)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2, $3, $4)`, domain, ip1, ip2, standaloneIP)
	})
	org := e.org(t, "Batch")
	if got := e.register(t, org.ID, map[string]any{"target": domain}); len(got) != 1 || got[0].Error != "" || got[0].AlreadyRegistered || got[0].Survey == nil {
		t.Fatalf("registering %s = %+v, want one new registration", domain, got)
	}

	// Standalone registration without organization_id: creates survey on first registration, skips on repeat.
	if first := e.register(t, 0, map[string]any{"target": standaloneIP}); len(first) != 1 || first[0].AlreadyRegistered || first[0].Survey == nil || first[0].Host.Membership != nil {
		t.Fatalf("standalone host register 1st = %+v, want new host with unbound survey", first)
	}
	if second := e.register(t, 0, map[string]any{"target": standaloneIP}); len(second) != 1 || !second[0].AlreadyRegistered || second[0].Survey != nil {
		t.Fatalf("standalone host register 2nd = %+v, want already_registered without duplicate survey", second)
	}

	items := []map[string]any{
		{"target": ip1, "remark": "seen in the TLS certificate of " + domain},
		{"target": "10.0.0.0/8"},
		{"target": domain},
		{"target": ip2, "origin_of": domain},
		{"target": domain, "origin_of": "example.org"},
		{"target": ip1},
	}
	got := e.register(t, org.ID, items...)
	if len(got) != len(items) {
		t.Fatalf("got %d results for %d items: %+v", len(got), len(items), got)
	}
	for i, it := range items {
		if got[i].Target != it["target"] {
			t.Fatalf("result %d is for %q, want %q (item order)", i, got[i].Target, it["target"])
		}
	}
	if r := got[0]; r.Error != "" || r.AlreadyRegistered || r.Host == nil || r.Host.Key != ip1 || r.Host.Membership == nil ||
		r.Host.Membership.Source != asset.SourceRegistered || r.Host.Membership.Remark != items[0]["remark"] ||
		r.Host.Membership.Kind != "user" || r.Host.Membership.ID != "admin" || r.Survey == nil || r.Survey.Status != survey.StatusQueued || r.Host.Survey == nil {
		t.Fatalf("result 0 = %+v, want %s registered by admin with its remark and a queued survey", r, ip1)
	}
	if r := got[1]; !strings.Contains(r.Error, "CIDR") || r.Host != nil || r.Survey != nil || r.AlreadyRegistered {
		t.Fatalf("result 1 = %+v, want only the CIDR error", r)
	}
	if r := got[4]; !strings.Contains(r.Error, "not an IP") || r.Host != nil || r.Survey != nil {
		t.Fatalf("result 4 = %+v, want only the origin_of error", r)
	}
	for _, i := range []int{2, 5} {
		if r := got[i]; r.Error != "" || !r.AlreadyRegistered || r.Survey != nil || r.Host == nil || r.Host.Key != items[i]["target"] {
			t.Fatalf("result %d = %+v, want %s already registered without a survey", i, r, items[i]["target"])
		}
	}
	if r := got[3]; r.Error != "" || r.AlreadyRegistered || r.Host == nil || r.Survey == nil ||
		r.Host.SourceMethod != survey.MethodOrigin || r.Host.SourceHost != domain ||
		!slices.ContainsFunc(r.Host.Relations, func(rel asset.HostRelation) bool {
			return rel.Kind == "origin" && rel.Direction == "in" && rel.Host == domain
		}) {
		t.Fatalf("result 3 = %+v, want %s registered as the origin of %s with provenance", r, ip2, domain)
	}

	var orgHosts struct {
		Items []wiring.HostView `json:"items"`
	}
	e.do(t, "GET", fmt.Sprintf("/api/v1/hosts?organization_id=%d", org.ID), nil, &orgHosts)
	if len(orgHosts.Items) != 3 {
		t.Fatalf("hosts = %+v, want the domain, %s and %s", orgHosts.Items, ip1, ip2)
	}

	tooMany := make([]map[string]any, maxRegisterItems+1)
	for i := range tooMany {
		tooMany[i] = map[string]any{"target": ip1}
	}
	for name, c := range map[string]struct {
		body any
		want int
	}{
		"no items":              {map[string]any{"organization_id": org.ID, "items": []any{}}, http.StatusBadRequest},
		"too many items":        {map[string]any{"organization_id": org.ID, "items": tooMany}, http.StatusBadRequest},
		"negative organization": {map[string]any{"organization_id": -1, "items": items[:1]}, http.StatusBadRequest},
		"a bare target":         {map[string]any{"organization_id": org.ID, "target": ip1}, http.StatusBadRequest},
		"unknown organization":  {map[string]any{"organization_id": 1 << 40, "items": items[:1]}, http.StatusNotFound},
	} {
		if code := e.do(t, "POST", "/api/v1/hosts", c.body, nil); code != c.want {
			t.Errorf("%s: status = %d, want %d", name, code, c.want)
		}
	}
}
