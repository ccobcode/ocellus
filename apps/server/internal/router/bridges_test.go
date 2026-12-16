package router

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/nodeexec"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/internal/rule"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func TestBridgesREST(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "bridges-rest")

	// Health endpoint works before and after bridge creation.
	var health bridge.Health
	if code := e.do(t, "GET", "/api/v1/bridges/health", nil, &health); code != http.StatusOK {
		t.Fatalf("GET /api/v1/bridges/health = %d, want 200", code)
	}

	// Create a private network; without bridges or nodes it is unreachable.
	var privNet asset.Network
	slug := fmt.Sprintf("corp-lan-%d", time.Now().UnixNano())
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            slug,
		"name":            "Corp LAN",
		"cidr":            "10.50.0.0/24",
	}, &privNet); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/networks = %d, want 201", code)
	}
	t.Cleanup(func() { _ = e.svc.Assets.DeleteNetwork(context.Background(), admin, privNet.ID) })

	// The plane ledger counts the active bridges covering each plane.
	coveringBridges := func() int64 {
		var rows httpx.Page[wiring.NetworkView]
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/networks?organization_id=%d", org.ID), nil, &rows); code != http.StatusOK {
			t.Fatalf("GET /api/v1/networks = %d", code)
		}
		for _, n := range rows.Items {
			if n.ID == privNet.ID {
				return n.Bridges
			}
		}
		t.Fatalf("private network %d missing from the plane ledger", privNet.ID)
		return 0
	}
	if n := coveringBridges(); n != 0 {
		t.Fatalf("private network bridges = %d before bridge creation, want 0", n)
	}

	// Create an active exposed proxy bridge: it exits on the public plane, so it reaches no private plane.
	var created bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "corp-exit",
		"hops": []map[string]any{
			{"kind": "proxy", "proxy_url": "http://proxyuser:supersecret@198.51.100.10:8080"},
		},
		"is_default": true,
		"strict":     true,
		"expose":     true,
		"remark":     "corp egress",
	}, &created); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/bridges = %d, want 201", code)
	}
	if created.Name != "corp-exit" || !created.IsDefault || !created.Strict || !created.Expose || !created.Enabled || !created.Ready {
		t.Fatalf("unexpected created bridge: %+v", created)
	}
	if created.GatewayUser != fmt.Sprintf("%d.corp-exit", org.ID) {
		t.Fatalf("gateway_user = %q, want %d.corp-exit", created.GatewayUser, org.ID)
	}
	if len(created.Hops) != 1 || strings.Contains(created.Hops[0].ProxyURL, "supersecret") {
		t.Fatalf("proxy password must be redacted in response: %+v", created.Hops)
	}

	if !slices.Equal(created.Reach, []int64{asset.PublicNetworkID}) {
		t.Fatalf("a proxy bridge reaches the public plane only, got %v", created.Reach)
	}
	if n := coveringBridges(); n != 0 {
		t.Fatalf("private network bridges = %d after a proxy bridge, want 0", n)
	}

	// A bridge whose last point is a node standing on privNet reaches privNet: the ledger counts it and the view lists it.
	n, _ := createNodeIn(t, e, fmt.Sprintf("rest-node-%d", time.Now().UnixNano()), privNet.ID)
	var viaNode wiring.BridgeView
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "corp-node",
		"hops":            []map[string]any{{"kind": "node", "node_id": n.ID}},
	}, &viaNode); code != http.StatusCreated {
		t.Fatalf("POST node bridge = %d, want 201", code)
	}
	if !slices.Equal(viaNode.Reach, []int64{privNet.ID}) || len(viaNode.ReachNetworks) != 1 || viaNode.ReachNetworks[0].Key != privNet.Key {
		t.Fatalf("a node bridge reaches the plane its node stands on, got %+v / %+v", viaNode.Reach, viaNode.ReachNetworks)
	}
	if n := coveringBridges(); n != 1 {
		t.Fatalf("private network bridges = %d after the node bridge, want 1", n)
	}

	// Reveal & rotate token.
	var tok1 bridge.TokenView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d/token", created.ID), nil, &tok1); code != http.StatusOK {
		t.Fatalf("GET /token = %d", code)
	}
	if tok1.AuthToken == "" || tok1.GatewayUser != created.GatewayUser {
		t.Fatalf("unexpected token view: %+v", tok1)
	}
	var tok2 bridge.TokenView
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/bridges/%d/rotate-token", created.ID), nil, &tok2); code != http.StatusOK {
		t.Fatalf("POST /rotate-token = %d", code)
	}
	if tok2.AuthToken == "" || tok2.AuthToken == tok1.AuthToken {
		t.Fatalf("rotate-token did not change token: before=%q after=%q", tok1.AuthToken, tok2.AuthToken)
	}

	// Update & list & delete.
	var updated bridge.Bridge
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", created.ID), map[string]any{
		"enabled": false,
		"remark":  "paused",
	}, &updated); code != http.StatusOK {
		t.Fatalf("PUT /api/v1/bridges/%d = %d", created.ID, code)
	}
	if updated.Enabled || updated.Remark != "paused" {
		t.Fatalf("unexpected updated bridge: %+v", updated)
	}
	for enabled, wantListed := range map[string]bool{"false": true, "true": false} {
		var page httpx.Page[bridge.Bridge]
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges?organization_id=%d&enabled=%s", org.ID, enabled), nil, &page); code != http.StatusOK {
			t.Fatalf("GET /api/v1/bridges?enabled=%s = %d", enabled, code)
		}
		if listed := slices.ContainsFunc(page.Items, func(b bridge.Bridge) bool { return b.ID == created.ID }); listed != wantListed {
			t.Fatalf("enabled=%s lists the disabled bridge = %v, want %v", enabled, listed, wantListed)
		}
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/bridges/%d", created.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("DELETE /api/v1/bridges/%d = %d", created.ID, code)
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", created.ID), nil, nil); code != http.StatusNotFound {
		t.Fatalf("GET deleted bridge = %d, want 404", code)
	}
}

func TestBridgeLiveNodeReverseTunnelAndGateway(t *testing.T) {
	// The unified external gateway listens on an ephemeral port: its address goes into the token views.
	gwLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gwLn.Close() })
	e := newE2EWith(t, e2eOptions{infra: func(in *wiring.Infra) { in.BridgeListenAddr = gwLn.Addr().String() }})
	org := e.org(t, "bridges-live-node")

	// Echo TCP target reachable from the node.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = echoLn.Close() })
	go func() {
		for {
			c, err := echoLn.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()

	// Expose the router over HTTP so a real ocellus-node agent can establish its WebSocket reverse tunnel.
	ts := httptest.NewServer(e.h)
	t.Cleanup(ts.Close)

	var nodeCreated struct {
		Node  node.Node `json:"node"`
		Token string    `json:"token"`
	}
	if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{
		"name": fmt.Sprintf("tunnel-node-%d", time.Now().UnixNano()),
	}, &nodeCreated); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/nodes = %d", code)
	}
	t.Cleanup(func() {
		_, _ = e.svc.Nodes.Revoke(context.Background(), admin, nodeCreated.Node.ID)
		_ = e.svc.Nodes.Delete(context.Background(), admin, nodeCreated.Node.ID)
	})

	nodeCtx, stopNode := context.WithCancel(context.Background())
	nodeDone := make(chan error, 1)
	go func() {
		nodeDone <- nodeexec.Run(nodeCtx, nodeexec.Config{
			Gateway:         ts.URL,
			Token:           nodeCreated.Token,
			Name:            nodeCreated.Node.Name,
			Capacity:        1,
			PortConcurrency: 8,
			Version:         "test",
			StateDir:        t.TempDir(),
			Ports:           []int{80},
		})
	}()
	t.Cleanup(func() {
		stopNode()
		select {
		case <-nodeDone:
		case <-time.After(3 * time.Second):
		}
	})

	deadline := time.Now().Add(5 * time.Second)
	for !e.svc.Bridges.Hub().Connected(nodeCreated.Node.ID) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for node %d reverse tunnel registration", nodeCreated.Node.ID)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Create an exposed node bridge (Hop #0 = node).
	var br bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "edge-node",
		"hops": []map[string]any{
			{"kind": "node", "node_id": nodeCreated.Node.ID},
		},
		"expose": true,
	}, &br); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/bridges = %d", code)
	}
	if !br.Ready {
		t.Fatalf("expected bridge.Ready = true when node reverse tunnel is connected: %+v", br)
	}

	// Test endpoint exercises the live reverse tunnel to echoLn.
	var testRes bridge.TestResult
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/bridges/%d/test", br.ID), map[string]any{
		"target": echoLn.Addr().String(),
	}, &testRes); code != http.StatusOK {
		t.Fatalf("POST /api/v1/bridges/%d/test = %d", br.ID, code)
	}
	if !testRes.OK || testRes.ExitKind != bridge.HopNode {
		t.Fatalf("bridge test result = %+v, want OK with exit_kind=node", testRes)
	}

	gwCtx, stopGW := context.WithCancel(context.Background())
	t.Cleanup(stopGW)
	go func() { _ = e.svc.Bridges.ServeExternal(gwCtx, gwLn) }()

	var tv bridge.TokenView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d/token", br.ID), nil, &tv); code != http.StatusOK {
		t.Fatalf("GET /token = %d", code)
	}

	// Dial echoLn via both SOCKS5 and HTTP CONNECT through the single-port gateway.
	for _, rawProxy := range []string{tv.SOCKS5URL, tv.HTTPURL} {
		if rawProxy == "" {
			t.Fatalf("expected non-empty proxy URL in token view: %+v", tv)
		}
		chain, err := dialer.OpenChain(context.Background(), []dialer.Hop{{
			Kind:     dialer.HopProxy,
			ProxyURL: rawProxy,
		}}, dialer.OpenOptions{})
		if err != nil {
			t.Fatalf("open chain via %s: %v", rawProxy, err)
		}
		conn, err := chain.DialContext(context.Background(), "tcp", echoLn.Addr().String())
		if err != nil {
			_ = chain.Close()
			t.Fatalf("dial via %s: %v", rawProxy, err)
		}
		const msg = "via-node-gw"
		_, _ = io.WriteString(conn, msg)
		buf := make([]byte, len(msg))
		if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != msg {
			_ = conn.Close()
			_ = chain.Close()
			t.Fatalf("echo via %s = %q (%v), want %q", rawProxy, string(buf), err, msg)
		}
		_ = conn.Close()
		_ = chain.Close()
	}

	// Wrong password must fail authentication.
	badURL := fmt.Sprintf("socks5h://%s:wrong-token@%s", url.User(tv.GatewayUser).Username(), gwLn.Addr().String())
	badChain, err := dialer.OpenChain(context.Background(), []dialer.Hop{{Kind: dialer.HopProxy, ProxyURL: badURL}}, dialer.OpenOptions{})
	if err == nil {
		if c, derr := badChain.DialContext(context.Background(), "tcp", echoLn.Addr().String()); derr == nil {
			_ = c.Close()
			t.Fatal("expected bad token to be rejected by gateway")
		}
		_ = badChain.Close()
	}

	// Revoking the node immediately disconnects its reverse tunnel.
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", nodeCreated.Node.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("POST /api/v1/nodes/%d/revoke = %d", nodeCreated.Node.ID, code)
	}
	if e.svc.Bridges.Hub().Connected(nodeCreated.Node.ID) {
		t.Fatalf("expected node %d reverse tunnel to disconnect on revoke", nodeCreated.Node.ID)
	}
}

func TestBridgeGlobalInheritanceNodeBridgesAndProbeRouting(t *testing.T) {
	e := newE2E(t)
	org := e.org(t, "bridge-norm")

	// 1. No global or workspace default bridge -> effective default is nil (direct 0-hop egress).
	var eff0 bridge.EffectiveView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/effective?organization_id=%d", org.ID), nil, &eff0); code != http.StatusOK {
		t.Fatalf("GET /api/v1/bridges/effective = %d", code)
	}
	if !eff0.Inherited || eff0.Effective != nil || eff0.Global != nil {
		t.Fatalf("fresh workspace with no default bridge should inherit direct (nil): %+v", eff0)
	}

	// 2. Global default bridge + workspace override + clearing back to global -> clearing global back to direct.
	var globalDef bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": 0,
		"name":            fmt.Sprintf("global-proxy-%d", time.Now().UnixNano()%100000),
		"hops": []map[string]any{
			{"kind": "proxy", "proxy_url": "http://198.51.100.54:8080"},
		},
		"is_default": true,
	}, &globalDef); code != http.StatusCreated {
		t.Fatalf("POST global default bridge = %d", code)
	}
	t.Cleanup(func() { _ = e.svc.Bridges.Delete(context.Background(), admin, 0, globalDef.ID) })

	var customDef bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "ws-override",
		"hops": []map[string]any{
			{"kind": "proxy", "proxy_url": "http://198.51.100.55:8080"},
		},
		"is_default": true,
	}, &customDef); code != http.StatusCreated {
		t.Fatalf("POST workspace default bridge = %d", code)
	}
	var eff1 bridge.EffectiveView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/effective?organization_id=%d", org.ID), nil, &eff1); code != http.StatusOK {
		t.Fatalf("GET effective after override = %d", code)
	}
	if eff1.Inherited || eff1.Effective == nil || eff1.Effective.ID != customDef.ID {
		t.Fatalf("expected workspace custom override, got %+v", eff1)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", customDef.ID), map[string]any{"is_default": false}, nil); code != http.StatusOK {
		t.Fatalf("clear workspace default = %d", code)
	}
	var eff2 bridge.EffectiveView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/effective?organization_id=%d", org.ID), nil, &eff2); code != http.StatusOK {
		t.Fatalf("GET effective after clear = %d", code)
	}
	if !eff2.Inherited || eff2.Effective == nil || eff2.Effective.ID != globalDef.ID {
		t.Fatalf("expected fallback to global default bridge, got %+v", eff2)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/bridges/%d", globalDef.ID), map[string]any{"is_default": false}, nil); code != http.StatusOK {
		t.Fatalf("clear global default = %d", code)
	}
	_ = e.do(t, "DELETE", fmt.Sprintf("/api/v1/bridges/%d", customDef.ID), nil, nil)
	_ = e.do(t, "DELETE", fmt.Sprintf("/api/v1/bridges/%d", globalDef.ID), nil, nil)

	// 3. A bridge ending at a node reaches the plane the node stands on, follows it when the node moves, and a revoked or deleted node
	// leaves the operator's bridge where it is: active, not ready, reaching nothing (the operator decides what to do with it).
	var privNet asset.Network
	slug := fmt.Sprintf("auto-lan-%d", time.Now().UnixNano())
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            slug,
		"name":            "Auto LAN",
		"cidr":            "10.88.0.0/24",
	}, &privNet); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/networks = %d", code)
	}
	t.Cleanup(func() { _ = e.svc.Assets.DeleteNetwork(context.Background(), admin, privNet.ID) })

	var createdNode struct {
		Node  node.Node `json:"node"`
		Token string    `json:"token"`
	}
	nodeName := fmt.Sprintf("edge-%d", time.Now().UnixNano()%100000)
	if code := e.do(t, "POST", "/api/v1/nodes", map[string]any{"name": nodeName, "network_id": privNet.ID}, &createdNode); code != http.StatusCreated {
		t.Fatalf("POST /api/v1/nodes = %d", code)
	}
	var viaNode bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{"organization_id": org.ID, "name": "via-edge",
		"hops": []map[string]any{{"kind": "node", "node_id": createdNode.Node.ID}}}, &viaNode); code != http.StatusCreated {
		t.Fatalf("POST node bridge = %d", code)
	}
	if !slices.Equal(viaNode.Reach, []int64{privNet.ID}) {
		t.Fatalf("the node bridge reaches the plane its node stands on, got %v want [%d]", viaNode.Reach, privNet.ID)
	}
	reachOf := func(id int64) []int64 {
		var b bridge.Bridge
		if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", id), nil, &b); code != http.StatusOK {
			t.Fatalf("GET bridge %d = %d", id, code)
		}
		return b.Reach
	}
	// Move the node onto another plane of the organization: the bridge's reach follows without anything being rewritten.
	var moved asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{"organization_id": org.ID, "slug": fmt.Sprintf("auto-lan2-%d", time.Now().UnixNano()),
		"name": "Auto LAN 2", "cidr": "10.89.0.0/24"}, &moved); code != http.StatusCreated {
		t.Fatalf("POST second network = %d", code)
	}
	t.Cleanup(func() { _ = e.svc.Assets.DeleteNetwork(context.Background(), admin, moved.ID) })
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/nodes/%d", createdNode.Node.ID), map[string]any{"network_id": moved.ID}, nil); code != http.StatusOK {
		t.Fatalf("PUT /api/v1/nodes/%d = %d", createdNode.Node.ID, code)
	}
	if got := reachOf(viaNode.ID); !slices.Equal(got, []int64{moved.ID}) {
		t.Fatalf("the bridge's reach follows its node to the new plane, got %v want [%d]", got, moved.ID)
	}
	if code := e.do(t, "POST", fmt.Sprintf("/api/v1/nodes/%d/revoke", createdNode.Node.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("revoke node = %d", code)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/nodes/%d", createdNode.Node.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("delete node = %d", code)
	}
	e.settle(t)
	var kept bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", viaNode.ID), nil, &kept); code != http.StatusOK || !kept.Enabled || kept.Ready || len(kept.Reach) != 0 {
		t.Fatalf("the deleted node's bridge = %d %+v, want it kept, enabled, not ready and reaching nothing", code, kept)
	}
	if code := e.do(t, "DELETE", fmt.Sprintf("/api/v1/bridges/%d", viaNode.ID), nil, nil); code != http.StatusOK {
		t.Fatalf("an operator deletes the bridge = %d", code)
	}

	// 4. Probe routing over bridges. Only nodes execute probes, so bring a public node online first.
	execNode := onlinePublicNode(t, e)
	//    (a) Public resource with no default bridge dials directly (mode=direct, bridge_id=nil) from the online public node.
	var pubResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"kind":            "aws",
		"username":        "AKIA1234567890TEST01",
		"password":        "secret",
	}, &pubResource); code != http.StatusCreated {
		t.Fatalf("POST public resource = %d", code)
	}
	var pubPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", pubResource.ID), nil, &pubPreview); code != http.StatusOK {
		t.Fatalf("GET public preview = %d", code)
	}
	if !pubPreview.Reachable || pubPreview.Mode != "direct" || pubPreview.EntryNodeID == nil || *pubPreview.EntryNodeID != execNode.ID || pubPreview.BridgeID != nil {
		t.Fatalf("expected public probe to dial directly from the public node when no default bridge is set, got %+v", pubPreview)
	}

	//    (b) Private RDS target without an explicit bridge targeting privNet is unreachable (no implicit SSH BFS).
	jumpHost, err := e.admit(org.ID, 0, "203.0.113.88")
	if err != nil {
		t.Fatalf("register jump host: %v", err)
	}
	rdsHost, err := e.admit(org.ID, privNet.ID, "10.88.0.10")
	if err != nil {
		t.Fatalf("register rds host: %v", err)
	}
	var sshResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         jumpHost.ID,
		"kind":            "ssh",
		"address":         "203.0.113.88:22",
		"username":        "ops",
		"password":        "pw",
	}, &sshResource); code != http.StatusCreated {
		t.Fatalf("POST ssh resource = %d", code)
	}
	var rdsResource resource.Resource
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         rdsHost.ID,
		"kind":            "postgresql",
		"address":         "10.88.0.10:5432",
		"username":        "postgres",
		"password":        "pw",
	}, &rdsResource); code != http.StatusCreated {
		t.Fatalf("POST rds resource = %d", code)
	}

	var privUnreach bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", rdsResource.ID), nil, &privUnreach); code != http.StatusOK {
		t.Fatalf("GET priv preview before bridge = %d", code)
	}
	if privUnreach.Reachable {
		t.Fatalf("expected private target without bridge to be unreachable, got %+v", privUnreach)
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": rdsResource.ID}, nil); code != http.StatusBadRequest {
		t.Fatalf("POST unreachable private probe = %d, want 400", code)
	}

	//    (c) The jump host is attached to privNet: the login on it is now a way in, computed from the topology (no bridge row) ...
	if err := e.svc.Assets.AttachHostNetwork(context.Background(), admin, org.ID, jumpHost.ID, privNet.ID, "10.88.0.1"); err != nil {
		t.Fatalf("attach the jump host to privNet: %v", err)
	}
	var computed bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", rdsResource.ID), nil, &computed); code != http.StatusOK {
		t.Fatalf("GET computed preview = %d", code)
	}
	if !computed.Reachable || computed.Mode != bridge.ModeComputed || computed.BridgeID != nil || computed.BridgeName != "" || computed.EntryNodeID == nil ||
		len(computed.Route) != 1 || computed.Route[0].ResourceID != sshResource.ID {
		t.Fatalf("the login on a host attached to privNet is a computed route into it, got %+v", computed)
	}

	//    ... and an operator's [resource(ssh)] bridge reaching privNet takes precedence over it.
	var sshBridge bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "ssh-bastion",
		"hops": []map[string]any{
			{"kind": "resource", "resource_id": sshResource.ID},
		},
	}, &sshBridge); code != http.StatusCreated {
		t.Fatalf("POST ssh bridge = %d", code)
	}
	if !sshBridge.Ready {
		t.Fatalf("expected ssh bridge ready while resource is valid: %+v", sshBridge)
	}
	// The view names what other domains own (the plane, the resource behind the hop) on create, get and in the list
	var named struct {
		Items []wiring.BridgeView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges?organization_id=%d&q=ssh-bastion", org.ID), nil, &named); code != http.StatusOK || len(named.Items) != 1 {
		t.Fatalf("GET bridges by name = %d %+v", code, named)
	}
	var got wiring.BridgeView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", sshBridge.ID), nil, &got); code != http.StatusOK {
		t.Fatalf("GET ssh bridge = %d", code)
	}
	for name, v := range map[string]wiring.BridgeView{"list": named.Items[0], "get": got} {
		if !slices.ContainsFunc(v.ReachNetworks, func(n wiring.NetworkRef) bool { return n.Key == privNet.Key }) || len(v.Hops) != 1 ||
			v.Hops[0].Label != sshResource.DisplayLabel() || v.Hops[0].Address == "" {
			t.Fatalf("%s: the bridge view lacks the plane or the resource's name: %+v", name, v)
		}
	}
	if sshBridge.Hops[0].Label != sshResource.DisplayLabel() {
		t.Fatalf("POST ssh bridge answered without the resource's name: %+v", sshBridge.Hops)
	}

	var privPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", rdsResource.ID), nil, &privPreview); code != http.StatusOK {
		t.Fatalf("GET priv preview after bridge = %d", code)
	}
	if !privPreview.Reachable || privPreview.Mode != bridge.ModeBridge || privPreview.EntryNodeID == nil || privPreview.BridgeID == nil || *privPreview.BridgeID != sshBridge.ID || len(privPreview.Route) != 1 {
		t.Fatalf("expected explicit ssh bridge preview, got %+v", privPreview)
	}

	var privTriggered struct {
		Probe probe.Probe     `json:"probe"`
		Route probe.RoutePlan `json:"route"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{
		"resource_id": rdsResource.ID,
	}, &privTriggered); code != http.StatusCreated {
		t.Fatalf("POST priv probe = %d", code)
	}
	if privTriggered.Probe.BridgeID == nil || *privTriggered.Probe.BridgeID != sshBridge.ID {
		t.Fatalf("expected probe bound to sshBridge #%d, got %+v", sshBridge.ID, privTriggered.Probe)
	}

	// 5. Invalidating the SSH resource marks sshBridge not ready.
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", sshResource.ID), map[string]any{"status": "invalid"}, nil); code != http.StatusOK {
		t.Fatalf("invalidate ssh resource = %d", code)
	}
	var refreshed bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", sshBridge.ID), nil, &refreshed); code != http.StatusOK {
		t.Fatalf("GET ssh bridge after invalidating resource = %d", code)
	}
	if refreshed.Ready {
		t.Fatalf("expected bridge.Ready = false when SSH hop resource is invalid: %+v", refreshed)
	}

	// 6. Merging privNet into dstNet rebinds the host's plane attachments inside the transaction, and the bridge's reach (derived from
	// them) follows to dstNet with nothing rewritten on the bridge.
	var dstNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("merged-dst-%d", time.Now().UnixNano()),
		"name":            "Merged Dst",
		"cidr":            "10.88.0.0/16",
	}, &dstNet); code != http.StatusCreated {
		t.Fatalf("POST dst network = %d", code)
	}
	t.Cleanup(func() {
		_ = e.svc.Bridges.Delete(context.Background(), admin, 0, sshBridge.ID)
		_ = e.svc.Assets.DeleteNetwork(context.Background(), admin, dstNet.ID)
	})
	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": privNet.ID,
		"target_network_id": dstNet.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("POST /api/v1/networks/merge = %d, want 200", code)
	}
	if got := reachOf(sshBridge.ID); !slices.Contains(got, dstNet.ID) || slices.Contains(got, privNet.ID) {
		t.Fatalf("the merged bridge's reach = %v, want dstNet %d and not privNet %d", got, dstNet.ID, privNet.ID)
	}
}

func TestFootholdRoutesAreComputedNotPersistedE2E(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "bridge-provenance-e2e")

	// Node on public network as workspace default bridge so every step runs cleanly through node claim/complete.
	n1, n1Token := createNode(t, e, fmt.Sprintf("prov-node-%d", time.Now().UnixNano()))
	nc := newNodeCall(t, e, n1Token)
	nc.heartbeat()
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "prov-default",
		"hops":            []map[string]any{{"kind": "node", "node_id": n1.ID}},
		"is_default":      true,
	}, nil); code != http.StatusCreated {
		t.Fatalf("create org default bridge = %d", code)
	}

	// 1. Valid SSH probe on bastion H1 -> attaches lan:host:H1 and local:host:H1 to H1 (so H1's login now stands on them) and
	// extracts a MySQL resource (127.0.0.1:3306) anchored to H1; nothing is persisted as a bridge and nothing is stamped on it.
	sshIP := fmt.Sprintf("198.51.%d.%d", 101+(time.Now().UnixNano()/1000)%150, 10+time.Now().UnixNano()%230)
	h1, err := e.admit(org.ID, 0, sshIP)
	if err != nil {
		t.Fatal(err)
	}
	var sshResource wiring.ResourceView
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{
		"organization_id": org.ID,
		"host_id":         h1.ID,
		"kind":            "ssh",
		"address":         sshIP + ":22",
		"username":        "ops",
		"password":        "ssh-secret",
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
		Summary: "SSH ops@" + sshIP,
		Networks: []nodeapi.DiscoveredNetwork{
			{Key: "local"},
			{Key: "lan", CIDR: "10.91.0.0/24", LocalIP: "10.91.0.5"},
		},
		Resources: []rule.ExtractedResource{{
			Kind:         "mysql",
			Title:        "Local MySQL",
			Address:      "127.0.0.1:3306",
			Username:     "root",
			Password:     "mysql-pass",
			SourcePath:   "/etc/app.env",
			SourceMethod: "process_env",
		}},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete ssh probe = %d", code)
	}

	lanNet, err := e.svc.Assets.NetworkByKey(ctx, fmt.Sprintf("lan:host:%d", h1.ID))
	if err != nil {
		t.Fatal(err)
	}
	localNet, err := e.svc.Assets.NetworkByKey(ctx, fmt.Sprintf("local:host:%d", h1.ID))
	if err != nil {
		t.Fatal(err)
	}
	planes, err := e.svc.Assets.HostPlanes(ctx, []int64{h1.ID})
	if err != nil || !slices.Contains(planes[h1.ID], lanNet.ID) || !slices.Contains(planes[h1.ID], localNet.ID) {
		t.Fatalf("H1 must stand on lan (%d) and local (%d) after the probe, got %v (%v)", lanNet.ID, localNet.ID, planes[h1.ID], err)
	}
	var orgBridges struct {
		Items []bridge.Bridge `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges?organization_id=%d", org.ID), nil, &orgBridges); code != http.StatusOK || len(orgBridges.Items) != 1 || orgBridges.Items[0].Name != "prov-default" {
		t.Fatalf("a probe must not materialize a bridge, got %d %+v", code, orgBridges.Items)
	}

	// 2. MySQL probe extracts Alibaba Cloud OSS resource (public, no pinned route).
	var mysqlList struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=mysql", org.ID), nil, &mysqlList); code != http.StatusOK || len(mysqlList.Items) != 1 {
		t.Fatalf("list mysql resources = %d %+v", code, mysqlList.Items)
	}
	mysqlResource := mysqlList.Items[0]
	if len(mysqlResource.Route) != 0 {
		t.Fatalf("the extracted resource is not pinned to a bridge, got %+v", mysqlResource)
	}
	if mysqlResource.HostID == nil || *mysqlResource.HostID != h1.ID || mysqlResource.NetworkID == nil || *mysqlResource.NetworkID != localNet.ID {
		t.Fatalf("a loopback read on H1 by the SSH login must anchor to H1 and live in its local plane, got %+v", mysqlResource)
	}
	var mysqlTrig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": mysqlResource.ID}, &mysqlTrig); code != http.StatusCreated {
		t.Fatalf("trigger mysql probe = %d", code)
	}
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claimOut); code != http.StatusOK || len(claimOut.Probes) != 1 {
		t.Fatalf("claim mysql probe = %d probes=%d", code, len(claimOut.Probes))
	}
	if code, _ := nc.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", mysqlTrig.Probe.ID), nodeapi.ProbeResult{
		Valid:   true,
		Summary: "MySQL root",
		Resources: []rule.ExtractedResource{{
			Kind:         "alibaba-cloud",
			Title:        "OSS Backup Key",
			Username:     "LTAI5tTestKey",
			Password:     "oss-secret-val",
			SourcePath:   "app.config",
			SourceMethod: "db_table",
		}},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete mysql probe = %d", code)
	}

	// 3. OSS probe (anchorHost == nil, not a login) reports 127.0.0.1:5432: it MUST NOT register 127.0.0.1 in public and gets
	// neither host_id nor bridge_id (which host it names is unknown); its route asks for host_id.
	var ossList struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=alibaba-cloud", org.ID), nil, &ossList); code != http.StatusOK || len(ossList.Items) != 1 {
		t.Fatalf("list oss resources = %d %+v", code, ossList.Items)
	}
	ossResource := ossList.Items[0]
	if len(ossResource.Route) != 0 {
		t.Fatalf("public OSS resource must not carry SSH bridge_id, got %+v", ossResource)
	}
	var ossTrig struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": ossResource.ID}, &ossTrig); code != http.StatusCreated {
		t.Fatalf("trigger oss probe = %d", code)
	}
	if code, _ := nc.post("/api/v1/nodes/claim", nodeapi.ClaimRequest{Hello: nc.hello, Free: 4}, &claimOut); code != http.StatusOK || len(claimOut.Probes) != 1 {
		t.Fatalf("claim oss probe = %d probes=%d", code, len(claimOut.Probes))
	}
	if code, _ := nc.post(fmt.Sprintf("/api/v1/nodes/probes/%d/complete", ossTrig.Probe.ID), nodeapi.ProbeResult{
		Valid:   true,
		Summary: "Alibaba Cloud OSS",
		Resources: []rule.ExtractedResource{{
			Kind:         "postgresql",
			Title:        "PG from OSS dump",
			Address:      "127.0.0.1:5432",
			Username:     "pgadmin",
			Password:     "pg-secret-oss",
			SourcePath:   "s3://backup/prod.env",
			SourceMethod: "bucket_object",
		}},
	}, nil); code != http.StatusOK {
		t.Fatalf("complete oss probe = %d", code)
	}

	var ossProbeAfter probe.Probe
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/%d", ossTrig.Probe.ID), nil, &ossProbeAfter); code != http.StatusOK {
		t.Fatalf("get oss probe = %d", code)
	}
	if strings.Contains(string(ossProbeAfter.Result), "backfill_errors") {
		t.Fatalf("OSS extracting 127.0.0.1:5432 must produce zero backfill_errors, got %s", string(ossProbeAfter.Result))
	}

	var pgList struct {
		Items []wiring.ResourceView `json:"items"`
	}
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources?organization_id=%d&kind=postgresql", org.ID), nil, &pgList); code != http.StatusOK || len(pgList.Items) != 1 {
		t.Fatalf("list pg resources = %d %+v", code, pgList.Items)
	}
	pgResource := pgList.Items[0]
	if pgResource.HostID != nil || len(pgResource.Route) != 0 {
		t.Fatalf("OSS-reported 127.0.0.1:5432 must keep host_id and bridge_id nil, got %+v", pgResource)
	}
	var pgPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", pgResource.ID), nil, &pgPreview); code != http.StatusOK || pgPreview.Reachable || !strings.Contains(pgPreview.Reason, "bind host_id") {
		t.Fatalf("preview OSS-reported 127.0.0.1:5432 = %d %+v, want unreachable asking for host_id", code, pgPreview)
	}

	// 4. The loopback was read through the SSH login, so its route is computed through that login every time: reachable, no bridge
	// row, executed by the default node, and the probe stores the computed hops.
	var provPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", mysqlResource.ID), nil, &provPreview); code != http.StatusOK ||
		!provPreview.Reachable || provPreview.BridgeID != nil || len(provPreview.Route) == 0 || provPreview.Route[len(provPreview.Route)-1].ResourceID != sshResource.ID {
		t.Fatalf("the login foothold preview must be a reachable computed route through the login, got %d %+v", code, provPreview)
	}
	var mysqlTrig2 struct {
		Probe probe.Probe `json:"probe"`
	}
	if code := e.do(t, "POST", "/api/v1/probes", map[string]any{"resource_id": mysqlResource.ID}, &mysqlTrig2); code != http.StatusCreated {
		t.Fatalf("trigger mysql probe via the login foothold = %d", code)
	}
	if mysqlTrig2.Probe.BridgeID != nil || len(mysqlTrig2.Probe.Route) == 0 {
		t.Fatalf("the probe stores the computed route and no bridge, got %+v", mysqlTrig2.Probe)
	}
	var mysqlUnstamped wiring.ResourceView
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/resources/%d", mysqlResource.ID), nil, &mysqlUnstamped); code != http.StatusOK || len(mysqlUnstamped.Route) != 0 {
		t.Fatalf("a computed route is never stamped onto the resource, got %d %+v", code, mysqlUnstamped)
	}

	// 5. Invalidating SSH resource keeps the operator's bridge row alive while flipping availability (preview & bridge.Ready);
	// re-validating restores both immediately.
	var directSSHBr bridge.Bridge
	if code := e.do(t, "POST", "/api/v1/bridges", map[string]any{
		"organization_id": org.ID,
		"name":            "ssh-direct-check",
		"hops":            []map[string]any{{"kind": "resource", "resource_id": sshResource.ID}},
	}, &directSSHBr); code != http.StatusCreated || !directSSHBr.Ready {
		t.Fatalf("create direct SSH bridge = %d %+v, want ready=true", code, directSSHBr)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", sshResource.ID), map[string]any{"status": "invalid"}, nil); code != http.StatusOK {
		t.Fatalf("invalidate ssh resource = %d", code)
	}
	var brNotReady bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", directSSHBr.ID), nil, &brNotReady); code != http.StatusOK || brNotReady.Ready {
		t.Fatalf("invalidating SSH must keep bridge row alive with ready=false, got %d %+v", code, brNotReady)
	}
	var unreachPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", mysqlResource.ID), nil, &unreachPreview); code != http.StatusOK || unreachPreview.Reachable {
		t.Fatalf("preview with invalid SSH foothold must be unreachable, got %d %+v", code, unreachPreview)
	}
	if code := e.do(t, "PUT", fmt.Sprintf("/api/v1/resources/%d", sshResource.ID), map[string]any{"status": "valid"}, nil); code != http.StatusOK {
		t.Fatalf("re-validate ssh resource = %d", code)
	}
	var brReadyAgain bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", directSSHBr.ID), nil, &brReadyAgain); code != http.StatusOK || !brReadyAgain.Ready {
		t.Fatalf("re-validating SSH must restore ready=true immediately, got %d %+v", code, brReadyAgain)
	}
	var reachAgainPreview bridge.Plan
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/probes/preview?resource_id=%d", mysqlResource.ID), nil, &reachAgainPreview); code != http.StatusOK || !reachAgainPreview.Reachable {
		t.Fatalf("re-validating SSH must restore probe reachability immediately, got %d %+v", code, reachAgainPreview)
	}

	// 6. Merging lan:host:H1 into a new private VPC network rebinds H1's plane attachments, and the reach of the bridge through H1's
	// login (derived from them) follows: it reaches the VPC and the local plane, no longer the old lan.
	var vpcNet asset.Network
	if code := e.do(t, "POST", "/api/v1/networks", map[string]any{
		"organization_id": org.ID,
		"slug":            fmt.Sprintf("vpc-merge-%d", time.Now().UnixNano()),
		"name":            "Prod VPC",
		"cidr":            "10.91.0.0/16",
	}, &vpcNet); code != http.StatusCreated {
		t.Fatalf("create vpcNet = %d", code)
	}
	var before bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", directSSHBr.ID), nil, &before); code != http.StatusOK ||
		!slices.Contains(before.Reach, lanNet.ID) || !slices.Contains(before.Reach, localNet.ID) {
		t.Fatalf("the bridge through H1's login reaches its lan and local planes, got %d %v", code, before.Reach)
	}
	if code := e.do(t, "POST", "/api/v1/networks/merge", map[string]any{
		"source_network_id": lanNet.ID,
		"target_network_id": vpcNet.ID,
	}, nil); code != http.StatusOK {
		t.Fatalf("merge lanNet into vpcNet = %d, want 200", code)
	}
	var mergedBr bridge.Bridge
	if code := e.do(t, "GET", fmt.Sprintf("/api/v1/bridges/%d", directSSHBr.ID), nil, &mergedBr); code != http.StatusOK {
		t.Fatalf("get merged bridge = %d", code)
	}
	if !slices.Contains(mergedBr.Reach, vpcNet.ID) || !slices.Contains(mergedBr.Reach, localNet.ID) || slices.Contains(mergedBr.Reach, lanNet.ID) {
		t.Fatalf("the merged reach must include vpc (%d) + local (%d) and drop the old lan (%d), got %v", vpcNet.ID, localNet.ID, lanNet.ID, mergedBr.Reach)
	}
}
