package router

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/wiring"
)

// TestResourceRouteIsAPinnedChainE2E: 资源的可达路由保存在网桥领域的 resource_routes 表: 经 PUT /api/v1/resources/{id}/route
// 复制自一条网桥 (之后网桥删了, 路由不变), 探针选路直接走它而不是现算; 不合规的链是 400 bridge.hopsInvalid (带原因), 经过资源自己是 bridge.routeThroughItself;
// 代理口令不进响应; DELETE 清空之后路线按此刻的拓扑现算.
func TestResourceRouteIsAPinnedChainE2E(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "PinnedRoute")
	tag := time.Now().UnixNano() / 1000 % 100000
	n1 := onlinePublicNode(t, e)

	var lan asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID, "slug": fmt.Sprintf("pin-lan-%d", tag), "name": "lan", "cidr": "10.88.0.0/16",
	}, &lan); code != http.StatusCreated {
		t.Fatalf("create the private plane = %d", code)
	}
	target := e.member(t, org.ID, lan.ID, "10.88.0.9")
	bastion, err := e.admit(org.ID, 0, fmt.Sprintf("198.51.%d.%d", 101+tag%150, 10+tag%230))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.svc.Assets.AttachHostNetwork(ctx, admin, org.ID, bastion.ID, lan.ID, "10.88.0.2"); err != nil {
		t.Fatal(err)
	}
	var login wiring.ResourceView
	if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID, "host_id": bastion.ID, "kind": "ssh", "address": bastion.Key + ":22", "username": "ops", "password": "ssh-secret",
	}, &login); code != http.StatusCreated {
		t.Fatalf("create the login = %d %s", code, body)
	}
	var via bridge.Bridge
	if code, body := e.doRaw(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": fmt.Sprintf("via-bastion-%d", tag),
		"hops": []map[string]any{{"kind": "node", "node_id": n1.ID}, {"kind": "resource", "resource_id": login.ID}}}, &via); code != http.StatusCreated {
		t.Fatalf("create the bridge = %d %s", code, body)
	}

	// 新建资源后再经 PUT /api/v1/resources/{id}/route 复制网桥此刻的点链; 响应里的跳带着显示名.
	var pg wiring.ResourceView
	if code, body := e.doRaw(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID, "host_id": target.ID, "kind": "postgresql", "address": "10.88.0.9:5432", "username": "app", "password": "pw",
	}, &pg); code != http.StatusCreated {
		t.Fatalf("create the resource = %d %s", code, body)
	}
	if code, body := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{
		"via_bridge_id": via.ID,
	}, &pg); code != http.StatusOK {
		t.Fatalf("pin copied bridge route = %d %s", code, body)
	}
	if len(pg.Route) != 2 || pg.Route[0].Kind != "node" || pg.Route[0].Label != n1.Name || pg.Route[1].ResourceID != login.ID || pg.Route[1].Label == "" {
		t.Fatalf("the pinned route = %+v, want [node %s, login %d] with names", pg.Route, n1.Name, login.ID)
	}
	preview := func() bridge.Plan {
		t.Helper()
		var plan bridge.Plan
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", pg.ID), nil, &plan); code != http.StatusOK {
			t.Fatalf("preview = %d", code)
		}
		return plan
	}
	plan := preview()
	if !plan.Reachable || plan.Mode != bridge.ModePinned || plan.BridgeID != nil || plan.BridgeName != "" || plan.EntryNodeID == nil || *plan.EntryNodeID != n1.ID ||
		len(plan.Route) != 2 || plan.Route[1].ResourceID != login.ID {
		t.Fatalf("a pinned route is followed as it is, got %+v", plan)
	}

	// 复制的是副本: 网桥删了, 路由与选路都不变.
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/bridges/%d", via.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete the bridge = %d", code)
	}
	e.settle(t)
	var got wiring.ResourceView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", pg.ID), nil, &got); code != http.StatusOK || len(got.Route) != 2 {
		t.Fatalf("the route outlives the bridge it was copied from, got %d %+v", code, got.Route)
	}
	if plan := preview(); !plan.Reachable || plan.EntryNodeID == nil || len(plan.Route) != 2 || plan.Route[1].ResourceID != login.ID {
		t.Fatalf("the route still routes after the bridge is gone, got %+v", plan)
	}

	// 校验错误直接透传网桥领域的错误码与词表键.
	if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{"via_bridge_id": via.ID}, nil); code != http.StatusNotFound {
		t.Fatalf("deleted bridge = %d %s, want 404", code, raw)
	}
	if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{"route": []map[string]any{{"kind": "resource", "resource_id": pg.ID}}}, nil); code != http.StatusBadRequest ||
		!strings.Contains(raw, `"key":"bridge.routeThroughItself"`) {
		t.Fatalf("the resource itself = %d %s, want 400 bridge.routeThroughItself", code, raw)
	}
	for name, body := range map[string]map[string]any{
		"a node after the first": {"route": []map[string]any{{"kind": "node", "node_id": n1.ID}, {"kind": "node", "node_id": n1.ID}}},
		"another organization":   {"route": []map[string]any{{"kind": "resource", "resource_id": 1 << 50}}},
	} {
		if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), body, nil); code != http.StatusBadRequest ||
			!strings.Contains(raw, `"key":"bridge.hopsInvalid"`) || !strings.Contains(raw, `"reason":"hop `) {
			t.Fatalf("%s = %d %s, want 400 bridge.hopsInvalid with its reason", name, code, raw)
		}
	}
	if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{"via_bridge_id": 1, "route": []map[string]any{{"kind": "node", "node_id": n1.ID}}}, nil); code != http.StatusBadRequest ||
		!strings.Contains(raw, `"key":"bridge.routeBoth"`) {
		t.Fatalf("both route and via_bridge_id = %d %s, want 400 bridge.routeBoth", code, raw)
	}
	if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{"route": []map[string]any{}}, nil); code != http.StatusBadRequest ||
		!strings.Contains(raw, `"key":"bridge.routeEmpty"`) {
		t.Fatalf("empty PUT route = %d %s, want 400 bridge.routeEmpty", code, raw)
	}

	// 代理口令不进响应.
	if code, raw := e.doRaw(t, "PUT", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), map[string]any{
		"route": []map[string]any{{"kind": "proxy", "proxy_url": "http://u:hunter2@198.51.100.20:8080"}},
	}, nil); code != http.StatusOK || strings.Contains(raw, "hunter2") || !strings.Contains(raw, "198.51.100.20") {
		t.Fatalf("pin a proxy hop = %d %s, want the password masked", code, raw)
	}

	// DELETE 清空: 路线按此刻的拓扑现算 (经站在 lan 上的登录).
	if code, raw := e.doRaw(t, "DELETE", fmt.Sprintf("/api/v1/resources/%d/route", pg.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("clear the route = %d %s", code, raw)
	}
	var cleared wiring.ResourceView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", pg.ID), nil, &cleared); code != http.StatusOK || len(cleared.Route) != 0 {
		t.Fatalf("after clear = %d %+v, want empty route", code, cleared.Route)
	}
	if plan := preview(); !plan.Reachable || plan.Mode != bridge.ModeComputed || plan.BridgeID != nil || len(plan.Route) != 1 || plan.Route[0].ResourceID != login.ID {
		t.Fatalf("without a pinned route the route is computed through the login standing on the plane, got %+v", plan)
	}
}
