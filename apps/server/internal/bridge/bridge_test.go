package bridge

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ccobcode/ocellus/internal/dialer"
)

// stubResolver knows every organization; it has no SSH resources.
type stubResolver struct{}

func (stubResolver) OrganizationExists(context.Context, int64) (bool, error) { return true, nil }

func (stubResolver) GetSSHResource(_ context.Context, id int64) (SSHResourceInfo, error) {
	return SSHResourceInfo{}, fmt.Errorf("resource %d not found", id)
}

func emptyChain(t *testing.T) *dialer.Chain {
	t.Helper()
	ch, err := dialer.OpenChain(context.Background(), nil, dialer.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return ch
}

func TestValidateHops(t *testing.T) {
	// Valid chains: 3 uniform concrete hop kinds (node at hop 0 only; resource/proxy anywhere).
	valid := [][]Hop{
		{{Kind: HopNode, NodeID: 5}},
		{{Kind: HopResource, ResourceID: 1}},
		{{Kind: HopProxy, ProxyURL: "http://10.0.0.2:8080"}},
		{{Kind: HopNode, NodeID: 5}, {Kind: HopResource, ResourceID: 9}, {Kind: HopProxy, ProxyURL: "socks5h://user:pw@10.0.0.1:1080"}},
		{{Kind: HopProxy, ProxyURL: "http://10.0.0.2:8080"}, {Kind: HopResource, ResourceID: 4}},
		{{Kind: HopResource, ResourceID: 4}, {Kind: HopResource, ResourceID: 5}},
	}
	for i, hops := range valid {
		if _, err := ValidateHops(hops); err != nil {
			t.Errorf("valid chain %d rejected: %v", i, err)
		}
	}

	// Invalid chains.
	invalid := [][]Hop{
		{},
		{{Kind: "local"}}, // retired local hop
		{{Kind: HopNode, NodeID: 1}, {Kind: HopNode, NodeID: 2}},                         // multiple node anchors
		{{Kind: HopResource, ResourceID: 1}, {Kind: HopNode, NodeID: 2}},                 // node after resource
		{{Kind: HopProxy, ProxyURL: "http://10.0.0.1:8080"}, {Kind: HopNode, NodeID: 2}}, // node after proxy
		{{Kind: HopResource, ResourceID: 4}, {Kind: HopResource, ResourceID: 4}},         // duplicate resource cycle
		{{Kind: HopProxy, ProxyURL: "ftp://bad:21"}},                                     // bad proxy scheme
	}
	for i, hops := range invalid {
		if _, err := ValidateHops(hops); err == nil {
			t.Errorf("invalid chain %d was accepted: %+v", i, hops)
		}
	}

}

func TestServiceGatewayAndContainerRelay(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Start an echo server to dial through bridges.
	echoLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echoLn.Close()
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

	// Start an upstream SOCKS5 proxy representing an internal jump proxy.
	upstreamProxy := &dialer.ProxyServer{
		Route: func(_ context.Context, user, pass string) (dialer.DialFunc, error) {
			if user != "up" || pass != "secretpw" {
				return nil, dialer.ErrProxyAuthRequired
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext, nil
		},
	}
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upLn.Close()
	go func() { _ = upstreamProxy.Serve(ctx, upLn) }()

	gwLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer gwLn.Close()
	svc := h.withGateway(gwLn.Addr().String())
	svc.AllowLoopbackExit = true
	go func() { _ = svc.ServeExternal(ctx, gwLn) }()

	// Connect an in-memory reverse tunnel representing a node.
	nodeID := h.org*1000 + 42
	// The node stands on a private network: under the strict default b1 only such a bridge can be named.
	h.dir.setNode(nodeID, NodeState{Name: "node-42", NetworkID: h.privateNetwork(t, h.org), Status: "active", Online: true})
	p1, p2 := net.Pipe()
	defer p1.Close()
	defer p2.Close()
	go func() { _ = dialer.ServeNodeTunnel(ctx, p2, nil) }()
	tc, err := dialer.NewTunnelClient(p1)
	if err != nil {
		t.Fatal(err)
	}
	unreg := svc.Hub().Register(nodeID, tc)
	defer unreg()

	// "corp-proxy": default, strict, exposed, one proxy hop with auth.
	b1, err := svc.Create(ctx, operatorActor, CreateInput{
		OrganizationID: h.org, Name: "corp-proxy",
		Hops:      []Hop{{Kind: HopProxy, ProxyURL: "socks5h://up:secretpw@" + upLn.Addr().String()}},
		IsDefault: true, Strict: true, Expose: true,
	})
	if err != nil {
		t.Fatalf("Create b1 failed: %v", err)
	}
	if strings.Contains(b1.Hops[0].ProxyURL, "secretpw") {
		t.Fatalf("expected proxy password redacted in Create response, got %q", b1.Hops[0].ProxyURL)
	}
	// "node-plane": not exposed, one node hop.
	b2, err := svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "node-plane", Hops: []Hop{{Kind: HopNode, NodeID: nodeID}}})
	if err != nil {
		t.Fatalf("Create b2 failed: %v", err)
	}
	if !b2.Ready {
		t.Fatalf("expected b2 ready while the node tunnel is connected")
	}

	// Updating the remark with the redacted proxy URL keeps the stored proxy password.
	newRemark := "updated-remark"
	if _, err := svc.Update(ctx, operatorActor, b1.ID, UpdateInput{Hops: &b1.Hops, Remark: &newRemark}); err != nil {
		t.Fatalf("Update b1 failed: %v", err)
	}
	tr, err := svc.Test(ctx, operatorActor, h.org, b1.ID, echoLn.Addr().String(), false)
	if err != nil || !tr.OK {
		t.Fatalf("Test b1 failed: res=%+v err=%v", tr, err)
	}

	// Reveal the external token and dial through the unified external gateway via SOCKS5H.
	tv, err := svc.GetToken(ctx, operatorActor, b1.ID)
	if err != nil || tv.AuthToken == "" || !strings.HasPrefix(tv.SOCKS5URL, fmt.Sprintf("socks5h://%d.corp-proxy:", h.org)) {
		t.Fatalf("unexpected TokenView: %+v err=%v", tv, err)
	}
	extDial, err := dialer.WrapProxyDialer((&net.Dialer{}).DialContext, tv.SOCKS5URL)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := extDial(ctx, "tcp", echoLn.Addr().String())
	if err != nil {
		t.Fatalf("external gateway dial b1 failed: %v", err)
	}
	_, _ = io.WriteString(conn, "ext-ok")
	buf := make([]byte, 6)
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "ext-ok" {
		t.Fatalf("external echo mismatch %q (%v)", string(buf), err)
	}
	_ = conn.Close()

	// An unexposed bridge is refused on the external gateway even with a valid token.
	tv2, err := svc.GetToken(ctx, operatorActor, b2.ID)
	if err != nil {
		t.Fatal(err)
	}
	extDial2, _ := dialer.WrapProxyDialer((&net.Dialer{}).DialContext, tv2.HTTPURL)
	if _, err := extDial2(ctx, "tcp", echoLn.Addr().String()); err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("expected 403 for unexposed bridge on external gateway, got %v", err)
	}

	// Container relay: an empty user takes the organization default (b1), user "node-plane" switches to b2 over the node tunnel.
	relayLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer relayLn.Close()
	go func() {
		for {
			c, err := relayLn.Accept()
			if err != nil {
				return
			}
			go svc.ServeContainerConn(ctx, h.org, c)
		}
	}()
	for user, msg := range map[string]string{"": "c-def!", "node-plane@": "c-nod!"} {
		d, err := dialer.WrapProxyDialer((&net.Dialer{}).DialContext, "socks5h://"+user+relayLn.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		c, err := d(ctx, "tcp", echoLn.Addr().String())
		if err != nil {
			t.Fatalf("container relay %q dial failed: %v", user, err)
		}
		_, _ = io.WriteString(c, msg)
		if _, err := io.ReadFull(c, buf); err != nil || string(buf) != msg {
			t.Fatalf("container relay %q echo mismatch %q (%v)", user, string(buf), err)
		}
		_ = c.Close()
	}
	if pol, err := svc.OrgPolicy(ctx, h.org); err != nil || !pol.HasDefault || !pol.Strict {
		t.Fatalf("unexpected OrgPolicy: %+v", pol)
	}

	// A node tunnel dropping closes only the pooled chains that start at that node.
	svc.poolMu.Lock()
	svc.pool[1] = &pooledChain{nodeID: nodeID, lastUsed: time.Now(), chain: emptyChain(t)}
	svc.pool[2] = &pooledChain{lastUsed: time.Now(), chain: emptyChain(t)}
	svc.poolMu.Unlock()
	svc.Hub().Disconnect(nodeID)
	svc.poolMu.Lock()
	_, kept := svc.pool[2]
	_, dropped := svc.pool[1]
	svc.poolMu.Unlock()
	if dropped || !kept {
		t.Fatalf("after the node disconnects its chain must close and the other stay (dropped=%v kept=%v)", !dropped, kept)
	}
	svc.CloseAllPooled()
}

func TestPooledChainUses(t *testing.T) {
	st := newState(nil, NewTunnelHub(), stubResolver{})
	t0 := time.Now()
	b := Bridge{ID: 7, OrganizationID: 3, UpdatedAt: t0, Hops: []Hop{{Kind: HopResource, ResourceID: 1}}}

	first := st.adopt(b, &pooledChain{orgID: 3, updatedAt: t0, chain: emptyChain(t)})
	// A second chain opened concurrently for the same row yields to the installed one.
	if got := st.adopt(b, &pooledChain{orgID: 3, updatedAt: t0, chain: emptyChain(t)}); got != first || first.active != 2 {
		t.Fatalf("concurrent open: got %p (active %d), want the installed chain %p with 2 uses", got, first.active, first)
	}
	st.release(first)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	conn, err := st.dialPooled(context.Background(), first, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// An old chain that still carries a connection is neither swept nor replaced.
	st.poolMu.Lock()
	first.lastUsed = t0.Add(-time.Hour)
	st.poolMu.Unlock()
	if n := st.sweepIdle(time.Minute); n != 0 {
		t.Fatalf("sweepIdle closed %d chains with a connection open", n)
	}
	if pc, err := st.getOrOpenPooled(context.Background(), b); err != nil || pc != first {
		t.Fatalf("getOrOpenPooled = %p, %v; want the chain in use", pc, err)
	}
	st.release(first)
	_ = conn.Close()
	_ = conn.Close()
	st.poolMu.Lock()
	active := first.active
	st.poolMu.Unlock()
	if active != 0 {
		t.Fatalf("after the connection closed the chain has %d uses, want 0", active)
	}
	st.poolMu.Lock()
	first.lastUsed = t0.Add(-time.Hour)
	st.poolMu.Unlock()
	if n := st.sweepIdle(time.Minute); n != 1 {
		t.Fatalf("sweepIdle closed %d chains, want the idle one", n)
	}

	// A caller holding an older row reuses the newer chain; a newer row replaces it.
	first = st.adopt(b, &pooledChain{orgID: 3, updatedAt: t0, chain: emptyChain(t)})
	st.release(first)
	stale := b
	stale.UpdatedAt = t0.Add(-time.Second)
	st.poolMu.Lock()
	reused := st.reusable(stale, time.Now())
	st.poolMu.Unlock()
	if reused != first {
		t.Fatalf("an older row did not reuse the newer chain")
	}
	newer := b
	newer.UpdatedAt = t0.Add(time.Second)
	if got := st.adopt(newer, &pooledChain{updatedAt: newer.UpdatedAt, chain: emptyChain(t)}); got == first {
		t.Fatalf("a newer row kept the chain of the older one")
	}
	st.closePooled(func(*pooledChain) bool { return true })

	if !targetRefused(fmt.Errorf("dial: %w", &ssh.OpenChannelError{Reason: ssh.ConnectionFailed, Message: "refused"})) {
		t.Fatalf("a refused SSH channel counts as a broken transport")
	}
	if targetRefused(io.EOF) {
		t.Fatalf("a dropped transport counts as a refused target")
	}
}

// TestCloseOrganizationPoolClosesItsChainsAndThoseOfGoneResources：组织删除之后关掉它的链，与跳板资源已不存在的链（借用它的资源作跳的
// 全局网桥）；资源都在的别的链留着。
func TestCloseOrganizationPoolClosesItsChainsAndThoseOfGoneResources(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	svc := h.svc
	h.dir.resources[11] = ResourceInfo{OrganizationID: 101, Kind: "ssh", Status: "valid"}
	svc.poolMu.Lock()
	svc.pool[1] = &pooledChain{orgID: 101, resourceIDs: []int64{11}, chain: emptyChain(t), lastUsed: time.Now()}
	svc.pool[2] = &pooledChain{orgID: 202, chain: emptyChain(t), lastUsed: time.Now()}
	svc.pool[3] = &pooledChain{orgID: 0, resourceIDs: []int64{11}, chain: emptyChain(t), lastUsed: time.Now()}
	svc.pool[4] = &pooledChain{orgID: 0, resourceIDs: []int64{11, 22}, chain: emptyChain(t), lastUsed: time.Now()}
	svc.poolMu.Unlock()
	if n, err := svc.CloseOrganizationPool(context.Background(), 202); err != nil || n != 2 {
		t.Fatalf("closed %d chains (%v), want organization 202's and the global one hopping through the gone resource 22", n, err)
	}
	svc.poolMu.Lock()
	_, kept1 := svc.pool[1]
	_, kept3 := svc.pool[3]
	left := len(svc.pool)
	svc.poolMu.Unlock()
	if !kept1 || !kept3 || left != 2 {
		t.Fatalf("the pool holds %d chains (101's kept %v, global through a live resource kept %v), want those 2", left, kept1, kept3)
	}
	svc.CloseAllPooled()
}

func TestRouteMemoFollowsMutations(t *testing.T) {
	h := newHarness(t, fakeExclusions{})
	ctx := context.Background()
	svc := h.svc
	if pol, err := svc.OrgPolicy(ctx, h.org); err != nil || pol.HasDefault {
		t.Fatalf("the organization has a default before any bridge exists: %+v", pol)
	}
	b, err := svc.Create(ctx, operatorActor, CreateInput{OrganizationID: h.org, Name: "def", IsDefault: true, Strict: true,
		Hops: proxyHops("http://198.51.100.9:8080")})
	if err != nil {
		t.Fatal(err)
	}
	if pol, err := svc.OrgPolicy(ctx, h.org); err != nil || !pol.HasDefault || !pol.Strict {
		t.Fatalf("after creating a strict default: %+v", pol)
	}
	strict := false
	if _, err := svc.Update(ctx, operatorActor, b.ID, UpdateInput{Strict: &strict}); err != nil {
		t.Fatal(err)
	}
	if pol, err := svc.OrgPolicy(ctx, h.org); err != nil || !pol.HasDefault || pol.Strict {
		t.Fatalf("after relaxing the default: %+v", pol)
	}
	if _, err := svc.resolveEnabled(ctx, h.org, "DEF"); err != nil {
		t.Fatalf("resolve by name: %v", err)
	}
	if err := svc.Delete(ctx, operatorActor, h.org, b.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.resolveEnabled(ctx, h.org, "def"); err == nil {
		t.Fatalf("a deleted bridge still resolves by name")
	}
	if pol, err := svc.OrgPolicy(ctx, h.org); err != nil || pol.HasDefault {
		t.Fatalf("after deleting the default: %+v", pol)
	}
}
