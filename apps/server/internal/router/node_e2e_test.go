package router

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/hook"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/nodeexec"
	"github.com/ccobcode/ocellus/internal/survey"
)

// testLog 把节点的日志写进测试输出.
type testLog struct{ t *testing.T }

func (w testLog) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

// listenPort 在 127.0.0.1 上开一个端口, 返回监听与端口号.
func listenPort(t *testing.T) (net.Listener, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln, ln.Addr().(*net.TCPAddr).Port
}

// TestRealNodeSurveysLocalServices 以真实的节点执行端 (internal/node) 经 HTTP 测绘本机:
// 启动心跳同步指纹规则库, 领取 localhost 域名任务完成解析与按名访问打标, 中心记录 127.0.0.1 派生溯源并自动创建 IP 测绘作业,
// 节点继续执行 127.0.0.1 扫描识别 FTP Banner 与 HTTP 端点并完成指纹打标.
func TestRealNodeSurveysLocalServices(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	forget := func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'domain' = 'localhost' OR payload->>'ip' IN ('127.0.0.1', '::1')`)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ('localhost', '127.0.0.1', '::1')`)
	}
	forget()
	t.Cleanup(forget)

	// Add a custom fingerprint rule so the real node syncs it on startup heartbeat and tags local HTTP observations.
	fpTag := fmt.Sprintf("node-e2e-app-%d", time.Now().UnixNano())
	var fpCreated struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/fingerprints", map[string]any{
		"name": fpTag, "category": "app", "rule_dsl": `http.header = "Server: node-e2e"`, "enabled": true,
	}, &fpCreated); code != http.StatusCreated {
		t.Fatalf("create fingerprint = %d", code)
	}
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM fingerprints WHERE id = $1`, fpCreated.ID)
	})

	// Local services: an FTP banner, an HTTP site and a closed port.
	ftp, ftpPort := listenPort(t)
	t.Cleanup(func() { _ = ftp.Close() })
	go func() {
		for {
			c, err := ftp.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(5 * time.Second))
				_, _ = c.Write([]byte("220 (vsFTPd 3.0.5)\r\n"))
				_, _ = c.Read(make([]byte, 256))
			}()
		}
	}()
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "node-e2e")
		_, _ = fmt.Fprintf(w, "<html><head><title>Node E2E %s</title></head></html>", r.Host)
	}))
	t.Cleanup(web.Close)
	webPort := web.Listener.Addr().(*net.TCPAddr).Port
	closed, closedPort := listenPort(t)
	_ = closed.Close()

	center := httptest.NewServer(e.h)
	t.Cleanup(center.Close)
	org := e.org(t, "RealNode")
	// The node runs on this machine: its loopback is the local plane of the host standing for the machine, and the node is bound to it.
	// 198.18/15 (基准测试段): 别的测绘测试的主机不在这一段 (UnixNano 在 macOS 上是微秒精度, 取模时先去掉末三位)
	us := time.Now().UnixNano() / 1000
	machine := e.member(t, org.ID, 0, fmt.Sprintf("198.18.%d.%d", us%250, 1+us/250%250))
	plane, err := e.svc.Assets.EnsureLocalPlane(ctx, admin, org.ID, machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	n, token := createNodeIn(t, e, fmt.Sprintf("e2e-%d", time.Now().UnixNano()), plane.ID)

	var regs struct {
		Items []struct {
			Survey *survey.Survey `json:"survey"`
		} `json:"items"`
	}
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{{"target": "localhost"}}}, &regs); code != http.StatusOK ||
		len(regs.Items) != 1 || regs.Items[0].Survey == nil {
		t.Fatalf("register localhost = %d %+v", code, regs)
	}
	reg := regs.Items[0]

	nctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() {
		done <- nodeexec.Run(nctx, nodeexec.Config{
			Gateway:         center.URL,
			Token:           token,
			Name:            "e2e-host",
			Capacity:        2,
			PortConcurrency: 8,
			Version:         "test",
			StateDir:        t.TempDir(),
			Ports:           []int{ftpPort, webPort, closedPort},
			Logger:          slog.New(slog.NewTextHandler(testLog{t}, nil)),
		})
	}()

	var orgSurveys struct {
		Items []survey.Survey `json:"items"`
	}
	deadline := time.Now().Add(90 * time.Second)
	for {
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/surveys?organization_id=%d", org.ID), nil, &orgSurveys); code != http.StatusOK {
			t.Fatalf("list surveys status = %d", code)
		}
		allSettled := len(orgSurveys.Items) >= 2
		for _, s := range orgSurveys.Items {
			if s.Status != survey.StatusSucceeded && s.Status != survey.StatusFailed {
				allSettled = false
				break
			}
		}
		if allSettled {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("the node stopped early: %v", err)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("surveys in org not settled in time: %+v", orgSurveys.Items)
		}
		time.Sleep(200 * time.Millisecond)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("nodeexec.Run = %v, want a clean stop", err)
	}

	job, tasks := e.do2Survey(t, reg.Survey.ID)
	if job.Status != survey.StatusSucceeded || job.Summary.IPs == nil || *job.Summary.IPs < 1 || job.Summary.Derived < 1 {
		t.Fatalf("domain survey = %+v, want succeeded with resolved IPs and derived IP survey", job)
	}
	for _, s := range orgSurveys.Items {
		if s.Status != survey.StatusSucceeded {
			t.Fatalf("survey %d (%s) = %+v, want succeeded", s.ID, s.Host, s)
		}
		_, stasks := e.do2Survey(t, s.ID)
		for _, task := range stasks {
			if task.Status != survey.StatusSucceeded || task.NodeName != n.Name {
				t.Fatalf("task %s = %s on %q, want succeeded on %s", task.Key, task.Status, task.NodeName, n.Name)
			}
		}
	}
	if len(tasks) != 1 || tasks[0].Kind != "domain" {
		t.Fatalf("localhost tasks = %+v, want 1 domain task", tasks)
	}

	// Verify 127.0.0.1 provenance from localhost survey, both in the machine's local plane.
	ipHost, err := e.svc.Assets.HostByKey(ctx, plane.Key+"/127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	domainHost, err := e.svc.Assets.HostByKey(ctx, plane.Key+"/localhost")
	if err != nil {
		t.Fatal(err)
	}
	if ipHost.SourceMethod != nodeapi.MethodDNS || ipHost.SourceHost != domainHost.Key || ipHost.SourceSurveyID == nil || *ipHost.SourceSurveyID != job.ID || ipHost.ScannedAt == nil {
		t.Fatalf("127.0.0.1 host = %+v, want DNS <- localhost (survey %d) and scanned", ipHost, job.ID)
	}

	// Endpoints on 127.0.0.1: the FTP service (its protocol) identified by Nerva, the HTTP service with title and synced fingerprint tag; nothing on closed port.
	type endpoint struct {
		protocol, title string
		tagged          bool
	}
	endpoints := map[int]endpoint{}
	rows, err := e.db.QueryContext(ctx, `SELECT port, COALESCE(protocol, ''), COALESCE(http_title, ''), $2 = ANY(technologies) FROM endpoints WHERE host_id = $3 AND port = ANY($1)`,
		[]int{ftpPort, webPort, closedPort}, fpTag, ipHost.ID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var port int
		var ep endpoint
		if err := rows.Scan(&port, &ep.protocol, &ep.title, &ep.tagged); err != nil {
			t.Fatal(err)
		}
		endpoints[port] = ep
	}
	rows.Close()
	if len(endpoints) != 2 || endpoints[ftpPort] != (endpoint{"ftp", "", false}) ||
		endpoints[webPort].protocol != "http" || endpoints[webPort].title != fmt.Sprintf("Node E2E 127.0.0.1:%d", webPort) || !endpoints[webPort].tagged {
		t.Fatalf("endpoints = %+v, want ftp on %d and tagged HTTP site on %d", endpoints, ftpPort, webPort)
	}

	// The site localhost:<port>, probed by name, served by 127.0.0.1, and tagged with fpTag.
	var title string
	var siteTagged bool
	if err := e.db.QueryRowContext(ctx, `
		SELECT COALESCE(s.http_title, ''), $2 = ANY(s.technologies) FROM sites s JOIN site_ips i ON i.site_id = s.id
		WHERE s.host_id = $3 AND s.port = $1 AND i.ip = '127.0.0.1'`, webPort, fpTag, domainHost.ID).Scan(&title, &siteTagged); err != nil ||
		title != fmt.Sprintf("Node E2E localhost:%d", webPort) || !siteTagged {
		t.Fatalf("site localhost:%d = title %q tagged %v, %v; want page served for Host localhost with tag %s", webPort, title, siteTagged, err, fpTag)
	}

	// The finished survey of the organization's host signals host.surveyed; the hosts and their assets reach Motive as projections.
	e.settle(t)
	if !slices.Contains(e.signals(org.ID), "host.surveyed "+hook.NodeID("host", domainHost.ID)) {
		t.Fatalf("Motive signals = %v, want host.surveyed of localhost", e.signals(org.ID))
	}
	items := e.projected(org.ID)
	for _, want := range []string{hook.NodeID("host", ipHost.ID), hook.NodeID("host", domainHost.ID)} {
		if !slices.ContainsFunc(items, func(it motiveItem) bool { return it.NodeID == want && it.Op != "delete" }) {
			t.Fatalf("Motive projection lacks %s: %+v", want, items)
		}
	}
	// The 127.0.0.1 scan is a survey derived from localhost: its reports refresh the IP host's stub without a survey.batch, and its end is
	// one host.surveyed on the IP host.
	for _, sig := range e.signalsOf(org.ID, "survey.batch") {
		if sig.NodeID == hook.NodeID("host", ipHost.ID) {
			t.Fatalf("the derived 127.0.0.1 scan signalled survey.batch %s, want only its end", sig.Report)
		}
	}
	if !slices.Contains(e.signals(org.ID), "host.surveyed "+hook.NodeID("host", ipHost.ID)) {
		t.Fatalf("Motive signals = %v, want host.surveyed of 127.0.0.1", e.signals(org.ID))
	}
	if got := e.node(t, n.ID); got.InstanceName != "e2e-host" || got.Version != "test" || got.Running != 0 || got.LastHeartbeatAt == nil {
		t.Fatalf("node = %+v, want instance e2e-host running version test with no task left", got)
	}
}
