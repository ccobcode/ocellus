package router

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/survey"
)

type registered struct {
	Items []struct {
		Target string `json:"target"`
		Error  string `json:"error"`
	} `json:"items"`
}

// 回环, 链路本地与 localhost 一类只在某一台主机上有意义: 公网平面不收 (指向它所属主机的局部平面), 局部平面里照常登记.
func TestPublicPlaneRefusesHostScopedTargets(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "Scoped")
	var out registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "items": []map[string]any{
		{"target": "127.0.0.1"}, {"target": "localhost"}, {"target": "169.254.169.254"},
	}}, &out); code != http.StatusOK || len(out.Items) != 3 {
		t.Fatalf("register = %d %+v", code, out)
	}
	for _, it := range out.Items {
		if !strings.Contains(it.Error, "local plane") {
			t.Errorf("%s in the public plane: %q, want it pointed to a local plane", it.Target, it.Error)
		}
	}
	machine := e.member(t, org.ID, 0, "198.19.0.200")
	plane, err := e.svc.Assets.EnsureLocalPlane(ctx, admin, org.ID, machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	var local registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{
		{"target": "127.0.0.1"},
	}}, &local); code != http.StatusOK || len(local.Items) != 1 || local.Items[0].Error != "" {
		t.Fatalf("127.0.0.1 in %s = %d %+v", plane.Key, code, local)
	}
}

// 私网平面里没有驻场节点时, 测绘任务经显式网桥 ([node(entry) -> ssh]) 选路: 任务锁定给网桥首跳节点,
// 领取时带着目标平面与装配好口令的跳板; 别的节点领不到它.
func TestSurveyTasksBehindABridgeGoToTheRouteEntryNode(t *testing.T) {
	e := newE2E(t)
	clearNodeQueue(t, e)
	ctx := context.Background()
	org := e.org(t, "Routed")
	tag := time.Now().UnixNano() / 1000 % 100000
	var plane asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID, "slug": fmt.Sprintf("corp-%d", tag), "name": "Corp", "cidr": "10.9.0.0/16",
	}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	// 198.18/15 (基准测试段): 别的测绘测试不用这一段, 跳板机自己的公网任务不会和它们的任务键撞上
	jumpIP := fmt.Sprintf("198.18.%d.%d", tag%250, 1+tag/250%250)
	var out registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "items": []map[string]any{{"target": jumpIP}}}, &out); code != http.StatusOK {
		t.Fatalf("register the jump host = %d %+v", code, out)
	}
	jump, err := e.svc.Assets.HostByKey(ctx, jumpIP)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Assets.AttachHostNetwork(ctx, admin, org.ID, jump.ID, plane.ID, "10.9.0.5"); err != nil {
		t.Fatal(err)
	}
	var resource struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID, "host_id": jump.ID, "kind": "ssh", "address": jumpIP + ":22", "username": "ubuntu", "password": "jump-secret",
	}, &resource); code != http.StatusCreated {
		t.Fatalf("create the jump resource = %d", code)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE resources SET status = 'valid' WHERE id = $1`, resource.ID); err != nil {
		t.Fatal(err)
	}

	entry, entryToken := createNode(t, e, fmt.Sprintf("entry-%d", tag))
	_, otherToken := createNode(t, e, fmt.Sprintf("other-%d", tag))
	nc, other := newNodeCall(t, e, entryToken), newNodeCall(t, e, otherToken)
	other.hello.InstanceID = "fedcba9876543210fedcba9876543210"
	if code, _ := nc.heartbeat(); code != http.StatusOK {
		t.Fatalf("entry heartbeat = %d", code)
	}
	if code, _ := other.heartbeat(); code != http.StatusOK {
		t.Fatalf("other heartbeat = %d", code)
	}
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            fmt.Sprintf("corp-via-entry-%d", tag),
		"hops": []map[string]any{
			{"kind": "node", "node_id": entry.ID},
			{"kind": "resource", "resource_id": resource.ID},
		},
	}, nil); code != http.StatusCreated {
		t.Fatalf("create explicit bridge for corp plane = %d", code)
	}

	var private registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{{"target": "10.9.0.20"}}}, &private); code != http.StatusOK || private.Items[0].Error != "" {
		t.Fatalf("register the private host = %d %+v", code, private)
	}
	find := func(tasks []nodeapi.Task) *nodeapi.Task {
		for i := range tasks {
			if tasks[i].Payload.IP == "10.9.0.20" {
				return &tasks[i]
			}
		}
		return nil
	}
	// 跳板机自己的公网任务谁都可以领; 私网主机的任务只给路线起点的节点
	if _, tasks := other.claim(8); find(tasks) != nil {
		t.Fatalf("another node claimed the routed task: %+v", tasks)
	}
	_, tasks := nc.claim(8)
	task := find(tasks)
	if task == nil {
		t.Fatalf("the entry node %d did not get the routed task: %+v", entry.ID, tasks)
	}
	if task.NetworkID != plane.ID || task.NetworkKey != plane.Key || len(task.Hops) != 1 {
		t.Fatalf("routed task = %+v, want plane %s and one hop", task, plane.Key)
	}
	hop := task.Hops[0]
	if hop.Kind != "ssh" || hop.Address != jumpIP+":22" || len(hop.Candidates) != 1 || hop.Candidates[0].Password != "jump-secret" {
		t.Fatalf("hop = %+v, want the jump host's SSH resource", hop)
	}
}

// brokenExclusions 是读不出来的排除规则.
type brokenExclusions struct{}

func (brokenExclusions) MatchExclusion(context.Context, int64, string, string) (*rule.Exclusion, error) {
	return nil, errors.New("exclusions unavailable")
}

func (brokenExclusions) MatchExclusionTx(context.Context, *journal.Tx, int64, string, string) (*rule.Exclusion, error) {
	return nil, errors.New("exclusions unavailable")
}

func (brokenExclusions) ActiveExclusions(context.Context, int64) ([]rule.Exclusion, error) {
	return nil, errors.New("exclusions unavailable")
}

// 读不出排除规则时域名任务不下发: 排除规则是授权边界, 节点不能不带它去解析和扫描.
func TestDomainTaskIsNotWiredWithoutItsExclusions(t *testing.T) {
	e := newE2E(t)
	// 同一套 Service, 只有测绘读的排除规则读不出来 (测绘的别的端口这里用不到)
	broken := *e.svc
	broken.Surveys = survey.NewService(e.db, e.svc.Journal, struct{ survey.AssetsTx }{}, struct{ survey.Organizations }{}, brokenExclusions{}, nil)
	d := Deps{Services: &broken}
	task := survey.Task{ID: -1, Kind: nodeapi.KindDomain, Payload: nodeapi.Payload{Domain: "example.com"}}
	if _, err := wireTask(context.Background(), d, task, map[int64]string{asset.PublicNetworkID: asset.PublicNetworkKey}); err == nil || !strings.Contains(err.Error(), "exclusions") {
		t.Fatalf("wireTask = %v, want an exclusions error", err)
	}
}

// 测绘现算路线含代理跳 (公网默认代理网桥 -> SSH 立足点, BridgeID 为空) 时, 领取在内存中带未脱敏原样点链走 AssembleRoute 装配成功.
func TestComputedSurveyRouteWithProxyAssemblesAtClaim(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "ProxyComputed")
	tag := time.Now().UnixNano() / 1000 % 100000
	var plane asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID, "slug": fmt.Sprintf("vpc-proxy-%d", tag), "name": "VPCProxy", "cidr": "10.19.0.0/16",
	}, &plane); code != http.StatusCreated {
		t.Fatalf("create network = %d", code)
	}
	jumpIP := fmt.Sprintf("198.18.%d.%d", (tag+7)%250, 1+(tag+7)/250%250)
	var out registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "items": []map[string]any{{"target": jumpIP}}}, &out); code != http.StatusOK {
		t.Fatalf("register jump host = %d %+v", code, out)
	}
	jump, err := e.svc.Assets.HostByKey(ctx, jumpIP)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Assets.AttachHostNetwork(ctx, admin, org.ID, jump.ID, plane.ID, "10.19.0.5"); err != nil {
		t.Fatal(err)
	}
	var res struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID, "host_id": jump.ID, "kind": "ssh", "address": jumpIP + ":22", "username": "ops", "password": "ssh-password",
	}, &res); code != http.StatusCreated {
		t.Fatalf("create jump ssh = %d", code)
	}
	if _, err := e.db.ExecContext(ctx, `UPDATE resources SET status = 'valid' WHERE id = $1`, res.ID); err != nil {
		t.Fatal(err)
	}
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            fmt.Sprintf("egress-proxy-%d", tag),
		"is_default":      true,
		"hops":            []map[string]any{{"kind": "proxy", "proxy_url": "socks5h://u:topsecret@198.51.100.9:1080"}},
	}, nil); code != http.StatusCreated {
		t.Fatalf("create default proxy bridge = %d", code)
	}
	_, pubToken := createNode(t, e, fmt.Sprintf("pub-%d", tag))
	pub := newNodeCall(t, e, pubToken)
	if code, _ := pub.heartbeat(); code != http.StatusOK {
		t.Fatalf("pub heartbeat = %d", code)
	}
	var priv registered
	if code := e.do(t, "POST", "/api/v1/hosts", map[string]any{"organization_id": org.ID, "network_id": plane.ID, "items": []map[string]any{{"target": "10.19.0.20"}}}, &priv); code != http.StatusOK || priv.Items[0].Error != "" {
		t.Fatalf("register private host = %d %+v", code, priv)
	}
	var got *nodeapi.Task
	// 跳板机自己的公网任务可能先被领走; 最多领两轮等到后台选路把私网任务锁给 pub.
	for range 2 {
		_, tasks := pub.claim(8)
		for i := range tasks {
			if tasks[i].Payload.IP == "10.19.0.20" {
				cp := tasks[i]
				got = &cp
				break
			}
		}
		if got != nil {
			break
		}
	}
	if got == nil {
		t.Fatalf("expected public node to claim the computed proxy+ssh survey task")
	}
	if len(got.Hops) != 2 || got.Hops[0].Kind != "proxy" || got.Hops[0].ProxyURL != "socks5h://u:topsecret@198.51.100.9:1080" ||
		got.Hops[1].Kind != "ssh" || len(got.Hops[1].Candidates) != 1 || got.Hops[1].Candidates[0].Password != "ssh-password" {
		t.Fatalf("assembled hops = %+v, want [unredacted proxy, ssh]", got.Hops)
	}
}
