package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/config"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// clearNodeQueue 让本包测试库 (见 TestMain) 里还在排队或执行的任务与探针失败: 它们是先跑的测试留下的, 留着会被这里的节点领走.
func clearNodeQueue(t *testing.T, e *e2e) {
	t.Helper()
	if _, err := e.db.ExecContext(context.Background(), `
		UPDATE node_tasks SET status = 'failed', error = 'left by an earlier test', node_id = NULL, lease_expires_at = NULL,
			finished_at = now()
		WHERE status IN ('queued', 'running')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.ExecContext(context.Background(), `
		UPDATE probes SET status = 'failed', error = 'left by an earlier test', node_id = NULL, lease_expires_at = NULL,
			finished_at = now()
		WHERE status IN ('queued', 'running')`); err != nil {
		t.Fatal(err)
	}
}

// createNode 经控制台接口建一个公网平面上的节点, 返回它与令牌; 测试结束时删掉.
func createNode(t *testing.T, e *e2e, name string) (node.Node, string) {
	t.Helper()
	return createNodeIn(t, e, name, 0)
}

// createNodeIn 同 createNode, 节点归属网络平面 networkID (0 是公网).
func createNodeIn(t *testing.T, e *e2e, name string, networkID int64) (node.Node, string) {
	t.Helper()
	var out struct {
		Node  node.Node `json:"node"`
		Token string    `json:"token"`
	}
	in := map[string]any{"name": name}
	if networkID > 0 {
		in["network_id"] = networkID
	}
	if code := e.do(t, "POST", "/api/v1/nodes", in, &out); code != http.StatusCreated {
		t.Fatalf("create node %s status = %d", name, code)
	}
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM nodes WHERE id = $1`, out.Node.ID)
	})
	return out.Node, out.Token
}

// onlinePublicNode 建一个公网节点并让它发一次心跳上线: 只有节点执行探针, 要触发探针的测试先要有它.
func onlinePublicNode(t *testing.T, e *e2e) node.Node {
	t.Helper()
	n, token := createNode(t, e, fmt.Sprintf("exec-%d", time.Now().UnixNano()))
	if code, _ := newNodeCall(t, e, token).heartbeat(); code != http.StatusOK {
		t.Fatalf("heartbeat of the executing node = %d", code)
	}
	return n
}

// nodeCall 以节点令牌调用节点接口.
type nodeCall struct {
	t        *testing.T
	h        http.Handler
	token    string
	protocol string
	hello    nodeapi.Hello
}

func newNodeCall(t *testing.T, e *e2e, token string) *nodeCall {
	return &nodeCall{t: t, h: e.h, token: token, protocol: strconv.Itoa(nodeapi.Protocol),
		hello: nodeapi.Hello{Name: "scanner-host", InstanceID: "0123456789abcdef0123456789abcdef", Capacity: 2}}
}

// post 发一个节点请求, 返回状态码与信封的 key; 2xx 时把 data 解到 out.
func (c *nodeCall) post(path string, body, out any) (int, string) {
	c.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	req := httptest.NewRequest("POST", path, bytes.NewReader(raw))
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(nodeapi.ProtocolHeader, c.protocol)
	req.Header.Set(nodeapi.VersionHeader, "1.2.3")
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var env struct {
		Key  string          `json:"key"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		c.t.Fatalf("POST %s: decode envelope: %v (%s)", path, err, rec.Body.String())
	}
	if out != nil && rec.Code/100 == 2 {
		if err := json.Unmarshal(env.Data, out); err != nil {
			c.t.Fatalf("POST %s: decode data: %v (%s)", path, err, env.Data)
		}
	}
	return rec.Code, env.Key
}

func (c *nodeCall) claim(free int) (int, []nodeapi.Task) {
	c.t.Helper()
	var out nodeapi.Claim
	code, _ := c.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: c.hello, Free: free}, &out)
	return code, out.Tasks
}

func (c *nodeCall) heartbeat(tasks ...nodeapi.Progress) (int, []int64) {
	c.t.Helper()
	var out nodeapi.Heartbeat
	code, _ := c.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: c.hello, Tasks: tasks}, &out)
	return code, out.Lost
}

func taskURL(id int64, action string) string {
	return fmt.Sprintf("/api/v1/nodes/tasks/%d/%s", id, action)
}

func (e *e2e) node(t *testing.T, id int64) wiring.NodeView {
	t.Helper()
	var page httpx.Page[wiring.NodeView]
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/nodes?ids=%d", id), nil, &page); code != http.StatusOK {
		t.Fatalf("list nodes status = %d", code)
	}
	for _, n := range page.Items {
		if n.ID == id {
			return n
		}
	}
	t.Fatalf("node %d is not listed", id)
	return wiring.NodeView{}
}

func (e *e2e) task(t *testing.T, id int64) (status string, attempts int, nodeID *int64) {
	t.Helper()
	if err := e.db.QueryRowContext(context.Background(), `SELECT status, attempts, node_id FROM node_tasks WHERE id = $1`, id).
		Scan(&status, &attempts, &nodeID); err != nil {
		t.Fatal(err)
	}
	return status, attempts, nodeID
}

// TestNodeAPI 走一遍节点接口: 控制台建节点与令牌, 鉴权, 协议版本拒绝, 领取 (长轮询被新任务叫醒), 心跳续约, 回报, 完成, 失败, 交还,
// 租约丢失回 409, 一个令牌一个实例, 吊销.
func TestNodeAPI(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	n := time.Now().UnixNano()
	ip1, ip2 := fmt.Sprintf("198.18.%d.%d", n%250+1, (n/250)%250+1), fmt.Sprintf("198.19.%d.%d", n%250+1, (n/250)%250+1)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM node_tasks WHERE payload->>'ip' IN ($1, $2)`, ip1, ip2)
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2)`, ip1, ip2)
	})
	org := e.org(t, "Nodes")
	register := func(ip string) {
		t.Helper()
		var out struct {
			Items []struct {
				Survey *survey.Survey `json:"survey"`
				Error  string         `json:"error"`
			} `json:"items"`
		}
		if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "items": []map[string]any{{"target": ip}}}, &out); code != http.StatusOK ||
			len(out.Items) != 1 || out.Items[0].Survey == nil {
			t.Fatalf("register %s = %d %+v", ip, code, out)
		}
	}

	// 1. The console creates a node; the token is shown once and only its hash is stored.
	name := fmt.Sprintf("scanner-%d", n)
	created, token := createNode(t, e, name)
	if !strings.HasPrefix(token, fmt.Sprintf("ocn_%d_", created.ID)) || created.Status != node.Active || created.Online {
		t.Fatalf("created %+v with token %q", created, token)
	}
	var hash string
	if err := e.db.QueryRowContext(ctx, `SELECT token_hash FROM nodes WHERE id = $1`, created.ID).Scan(&hash); err != nil || strings.Contains(token, hash) {
		t.Fatalf("stored token hash %q (%v) must not be the token", hash, err)
	}
	if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{"name": name}, nil); code != http.StatusConflict {
		t.Fatalf("a second active node named %s = %d, want 409", name, code)
	}
	if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{"name": "bad name!"}, nil); code != http.StatusBadRequest {
		t.Fatalf("an invalid name = %d, want 400", code)
	}

	// 2. Authentication: the node API takes only node tokens; the console API does not take node tokens.
	nc := newNodeCall(t, e, token)
	flipped := token[:len(token)-1] + map[bool]string{true: "1", false: "0"}[strings.HasSuffix(token, "0")]
	for _, bad := range []string{"", "ocn_1_nope", flipped, e.token} {
		other := *nc
		other.token = bad
		if code, key := other.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: nc.hello}, nil); code != http.StatusUnauthorized || key != "node.unauthenticated" {
			t.Fatalf("token %q = %d %s, want 401 node.unauthenticated", bad, code, key)
		}
	}
	req := httptest.NewRequest("GET", "/api/v1/nodes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("the console API with a node token = %d, want 401", rec.Code)
	}

	// 3. Another protocol version is refused with 426; the nodes page shows the node needs an upgrade.
	old := *nc
	old.protocol = strconv.Itoa(nodeapi.Protocol + 41)
	if code, key := old.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 1}, nil); code != http.StatusUpgradeRequired || key != "node.upgradeRequired" {
		t.Fatalf("protocol %s = %d %s, want 426", old.protocol, code, key)
	}
	if got := e.node(t, created.ID); !got.NeedsUpgrade || got.Version != "1.2.3" || got.Online {
		t.Fatalf("after the refusal the node = %+v, want needs_upgrade with version 1.2.3, offline", got)
	}

	// 4. A long-poll claim waits for work and wakes up when a registration queues a task.
	type claimed struct {
		code  int
		tasks []nodeapi.Task
		took  time.Duration
	}
	got := make(chan claimed, 1)
	go func() {
		start := time.Now()
		code, tasks := nc.claim(5)
		got <- claimed{code, tasks, time.Since(start)}
	}()
	time.Sleep(300 * time.Millisecond)
	register(ip1)
	c := <-got
	if c.code != http.StatusOK || len(c.tasks) != 1 || c.tasks[0].Kind != nodeapi.KindIP || c.tasks[0].Payload.IP != ip1 ||
		c.tasks[0].Attempts != 1 || c.took > 4*time.Second {
		t.Fatalf("claim = %d %+v after %s, want the ip scan of %s right after it was queued", c.code, c.tasks, c.took, ip1)
	}
	scan := c.tasks[0]
	if node := e.node(t, created.ID); !node.Online || node.NeedsUpgrade || node.InstanceName != "scanner-host" || node.Capacity != 2 || node.Running != 1 {
		t.Fatalf("after the claim the node = %+v, want online with one running task", node)
	}

	// 5. Heartbeats renew held leases, name the lost ones, and differentially sync fingerprint rules by revision.
	var hb1 nodeapi.Heartbeat
	if code, _ := nc.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{
		Hello: nc.hello,
		Tasks: []nodeapi.Progress{{ID: scan.ID, Progress: json.RawMessage(`{"ports_done":10}`)}, {ID: 987654321}},
	}, &hb1); code != http.StatusOK || !slices.Equal(hb1.Lost, []int64{987654321}) || hb1.RuleRevision == "" || len(hb1.Rules) == 0 {
		t.Fatalf("first heartbeat = %d %+v, want lost [987654321] and full rule sync", code, hb1)
	}
	nc.hello.RuleRevision = hb1.RuleRevision
	var hb2 nodeapi.Heartbeat
	if code, _ := nc.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: nc.hello}, &hb2); code != http.StatusOK ||
		hb2.RuleRevision != hb1.RuleRevision || len(hb2.Rules) != 0 {
		t.Fatalf("matching-revision heartbeat = %d %+v, want same revision and empty rules delta", code, hb2)
	}
	fpName := fmt.Sprintf("custom-fp-%d", n)
	var fpCreated struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/fingerprints", map[string]any{
		"name": fpName, "category": "app", "rule_dsl": `http.header = "X-Test-Node"`, "enabled": true,
	}, &fpCreated); code != http.StatusCreated {
		t.Fatalf("create fingerprint status = %d", code)
	}
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `DELETE FROM fingerprints WHERE id = $1`, fpCreated.ID)
	})
	var hb3 nodeapi.Heartbeat
	if code, _ := nc.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: nc.hello}, &hb3); code != http.StatusOK ||
		hb3.RuleRevision == hb1.RuleRevision || len(hb3.Rules) == 0 {
		t.Fatalf("heartbeat after fingerprint update = %d %+v, want new revision and refreshed rules", code, hb3)
	}
	nc.hello.RuleRevision = hb3.RuleRevision

	// 6. Batches are checked against the leased task; completion ends it; afterwards the lease is gone (409).
	if code, _ := nc.post(taskURL(scan.ID, "batches"), nodeapi.Batch{Observations: []json.RawMessage{obs(map[string]any{"ip": ip1, "port": 22, "protocol": "ssh"})}}, nil); code != http.StatusOK {
		t.Fatalf("batch = %d", code)
	}
	if code, _ := nc.post(taskURL(scan.ID, "batches"), nodeapi.Batch{Observations: []json.RawMessage{obs(map[string]any{"ip": ip2, "port": 22})}}, nil); code != http.StatusBadRequest {
		t.Fatalf("a batch for another IP = %d, want 400", code)
	}
	if code, _ := nc.post(taskURL(scan.ID, "batches"), nodeapi.Batch{Observations: []json.RawMessage{obs(map[string]any{"ip": ip1, "port": 22, "colour": "red"})}}, nil); code != http.StatusBadRequest {
		t.Fatalf("an observation with an unknown field = %d, want 400", code)
	}
	if code, _ := nc.post(taskURL(scan.ID, "complete"), nodeapi.Result{Observations: []json.RawMessage{obs(map[string]any{"ip": ip1, "port": 80, "protocol": "http"})}}, nil); code != http.StatusOK {
		t.Fatalf("complete = %d", code)
	}
	if status, _, _ := e.task(t, scan.ID); status != survey.StatusSucceeded {
		t.Fatalf("completed task status = %s", status)
	}
	if code, _ := nc.post(taskURL(scan.ID, "complete"), nodeapi.Result{}, nil); code != http.StatusConflict {
		t.Fatalf("completing again = %d, want 409", code)
	}
	if code, _ := nc.post(taskURL(scan.ID, "batches"), nodeapi.Batch{}, nil); code != http.StatusConflict {
		t.Fatalf("a batch for a finished task = %d, want 409", code)
	}

	// 7. A failure returns the task to the queue and counts the attempt; a release returns it without counting.
	register(ip2)
	code, tasks := nc.claim(1)
	if code != http.StatusOK || len(tasks) != 1 || tasks[0].Payload.IP != ip2 {
		t.Fatalf("claim = %d %+v, want the ip task of %s", code, tasks, ip2)
	}
	second := tasks[0]
	if code, _ := nc.post(taskURL(second.ID, "fail"), nodeapi.Failure{Reason: "network unreachable"}, nil); code != http.StatusOK {
		t.Fatalf("fail = %d", code)
	}
	if status, attempts, _ := e.task(t, second.ID); status != survey.StatusQueued || attempts != 1 {
		t.Fatalf("failed task = %s after %d attempts, want queued after 1", status, attempts)
	}
	if code, tasks = nc.claim(1); code != http.StatusOK || len(tasks) != 1 || tasks[0].ID != second.ID || tasks[0].Attempts != 2 {
		t.Fatalf("claim again = %d %+v, want the same task on attempt 2", code, tasks)
	}
	if code, _ := nc.post(taskURL(second.ID, "release"), struct{}{}, nil); code != http.StatusOK {
		t.Fatalf("release = %d", code)
	}
	if status, attempts, nodeID := e.task(t, second.ID); status != survey.StatusQueued || attempts != 1 || nodeID != nil {
		t.Fatalf("released task = %s, %d attempts, node %v; want queued, 1 attempt, no node", status, attempts, nodeID)
	}
	if code, _ := nc.post(taskURL(second.ID, "release"), struct{}{}, nil); code != http.StatusConflict {
		t.Fatalf("releasing a task the node no longer holds = %d, want 409", code)
	}

	// 8. One token serves one instance at a time.
	other := *nc
	other.hello.InstanceID = "fedcba9876543210fedcba9876543210"
	if code, key := other.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: other.hello}, nil); code != http.StatusConflict || key != "node.instanceConflict" {
		t.Fatalf("a second instance = %d %s, want 409 node.instanceConflict", code, key)
	}
	tunnel := httptest.NewRequest("GET", nodeapi.TunnelPath, nil)
	tunnel.Header.Set("Authorization", "Bearer "+other.token)
	tunnel.Header.Set(nodeapi.ProtocolHeader, other.protocol)
	tunnel.Header.Set(nodeapi.InstanceHeader, other.hello.InstanceID)
	rec = httptest.NewRecorder()
	e.h.ServeHTTP(rec, tunnel)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "node.instanceConflict") {
		t.Fatalf("a second instance's tunnel = %d %s, want 409 node.instanceConflict", rec.Code, rec.Body.String())
	}

	// 9. Revoking: the token stops working at once and the node's running task returns to the queue without counting the attempt.
	if code, tasks = nc.claim(1); code != http.StatusOK || len(tasks) != 1 || tasks[0].ID != second.ID {
		t.Fatalf("claim = %d %+v, want %d", code, tasks, second.ID)
	}
	var revoked node.Node
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", created.ID), nil, &revoked); code != http.StatusOK || revoked.Status != node.Revoked || revoked.Online {
		t.Fatalf("revoke = %d %+v", code, revoked)
	}
	e.settle(t) // returning the node's work is a node.revoked reaction
	if status, attempts, _ := e.task(t, second.ID); status != survey.StatusQueued || attempts != 1 {
		t.Fatalf("the revoked node's task = %s after %d attempts, want queued after 1", status, attempts)
	}
	if code, key := nc.post("/api/v1/nodes/heartbeat", nodeapi.HeartbeatRequest{Hello: nc.hello}, nil); code != http.StatusForbidden || key != "node.revoked" {
		t.Fatalf("a revoked node's heartbeat = %d %s, want 403 node.revoked", code, key)
	}

	// 10. The name of a revoked node is free again; both stay listed.
	again, _ := createNode(t, e, name)
	if again.ID == created.ID || e.node(t, created.ID).Status != node.Revoked {
		t.Fatalf("recreating %s gave %+v", name, again)
	}
}

// TestDeleteNode: 在用的节点先吊销才能删; 删了的节点不在列表里. 吊销了还没删的节点挡住平面删除, 删掉之后平面可删.
func TestDeleteNode(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "Node deletion")
	var plane struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("lab-%d", time.Now().UnixNano()),
		"name":            "Lab",
	}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	var created struct {
		Node node.Node `json:"node"`
	}
	name := fmt.Sprintf("node-del-%d", time.Now().UnixNano())
	if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{"name": name, "network_id": plane.ID}, &created); code != http.StatusCreated {
		t.Fatalf("create node = %d", code)
	}
	id := created.Node.ID
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/nodes/%d", id), nil, nil); code != http.StatusConflict {
		t.Fatalf("deleting an active node = %d, want 409", code)
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", id), nil, nil); code != http.StatusOK {
		t.Fatalf("revoke = %d", code)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/networks/%d", plane.ID), nil, nil); code != http.StatusConflict {
		t.Fatalf("deleting a plane that still lists a revoked node = %d, want 409", code)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/nodes/%d", id), nil, nil); code != http.StatusOK {
		t.Fatalf("deleting the revoked node = %d", code)
	}
	var listed httpx.Page[node.Node]
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/nodes?ids=%d", id), nil, &listed); code != http.StatusOK || listed.Total != 0 {
		t.Fatalf("nodes after deleting %d = %d %+v", id, code, listed)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/nodes/%d", id), nil, nil); code != http.StatusNotFound {
		t.Fatalf("deleting it again = %d, want 404", code)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/networks/%d", plane.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("deleting the plane once its node is deleted = %d", code)
	}
}

// 领到任务之后回答装配失败 (读不出指纹规则) 时, 领到的任务交还队列, 这次领取不计入尝试次数.
func TestClaimReleasesTasksItCannotHandOver(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "Claim release")
	tag := time.Now().UnixNano() / 1000 % 100000
	var plane asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID, "slug": fmt.Sprintf("rel-%d", tag), "name": "Release", "cidr": "10.78.0.0/16",
	}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	reg, err := e.svc.Surveys.Register(ctx, admin, survey.RegisterInput{
		OrganizationID: org.ID, NetworkID: plane.ID, RegisterItem: survey.RegisterItem{Target: "10.78.0.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, tasks := e.do2Survey(t, reg.Survey.ID)
	if len(tasks) != 1 {
		t.Fatalf("tasks = %+v, want one", tasks)
	}
	_, token := createNodeIn(t, e, fmt.Sprintf("rel-node-%d", tag), plane.ID)

	closed, err := pgdb.Open(ctx, os.Getenv("TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	// 同一套 Service, 只有读指纹规则的资产库连着一个关掉的库
	broken := *e.svc
	broken.Assets = asset.NewService(closed, e.svc.Journal, asset.Ports{})
	h, err := New(Deps{
		Services: &broken,
		Config:   config.Config{AdminUsername: "admin", AdminPassword: "test-password", AuthSecret: "test-ocellus-secret-0123456789abcdef"},
		PingDB:   e.db.PingContext,
	})
	if err != nil {
		t.Fatal(err)
	}
	nc := newNodeCall(t, e, token)
	nc.h = h
	if code, _ := nc.claim(4); code != http.StatusInternalServerError {
		t.Fatalf("claim with unreadable rules = %d, want 500", code)
	}
	if status, attempts, nodeID := e.task(t, tasks[0].ID); status != survey.StatusQueued || attempts != 0 || nodeID != nil {
		t.Fatalf("task after the failed claim = %s, %d attempts, node %v; want queued, 0 attempts, no node", status, attempts, nodeID)
	}
}

// 中心停机 (Deps.Closing 关闭) 时, 等着任务的领取立刻回答空的领取, 不等满长轮询.
func TestClaimLongPollEndsOnShutdown(t *testing.T) {
	closing := make(chan struct{})
	e := newE2EWith(t, e2eOptions{deps: func(d *Deps) { d.Closing = closing }})
	tag := time.Now().UnixNano() / 1000 % 100000
	var plane asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": e.org(t, "Claim shutdown").ID, "slug": fmt.Sprintf("idle-%d", tag), "name": "Idle",
	}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	_, token := createNodeIn(t, e, fmt.Sprintf("idle-node-%d", tag), plane.ID)
	nc := newNodeCall(t, e, token)
	type answer struct {
		code  int
		tasks []nodeapi.Task
	}
	done := make(chan answer, 1)
	go func() {
		code, tasks := nc.claim(1)
		done <- answer{code, tasks}
	}()
	time.Sleep(300 * time.Millisecond)
	close(closing)
	select {
	case a := <-done:
		if a.code != http.StatusOK || len(a.tasks) != 0 {
			t.Fatalf("claim on shutdown = %d %+v, want an empty claim", a.code, a.tasks)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the claim long poll did not end on shutdown")
	}
}
