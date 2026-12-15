package dialer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
)

func startEchoServer(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestSafeLocalDialBlocksMetadataLoopbackAndHostIPs(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"::1",
		"0.0.0.0",
		"169.254.169.254",
		"100.100.100.200",
		"fe80::1",
		"fd00:ec2::254",
	}
	for _, raw := range blocked {
		ip := netip.MustParseAddr(raw)
		if err := CheckLocalIP(ip, false); !errors.Is(err, ErrTargetBlocked) {
			t.Errorf("expected %s to be blocked, got %v", raw, err)
		}
	}
	for _, host := range []string{"localhost", "sub.localhost", "host.docker.internal", "metadata.google.internal"} {
		if _, err := CheckLocalHost(context.Background(), host, SafeLocalOptions{}); !errors.Is(err, ErrTargetBlocked) {
			t.Errorf("expected hostname %s to be blocked, got %v", host, err)
		}
	}
	// DNS rebinding / resolving to blocked IP must be rejected.
	_, err := CheckLocalHost(context.Background(), "evil.example", SafeLocalOptions{
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
		},
	})
	if !errors.Is(err, ErrTargetBlocked) {
		t.Fatalf("expected DNS resolving to metadata IP to be blocked, got %v", err)
	}
	// Regular external or non-host target IP is allowed.
	ip, err := CheckLocalHost(context.Background(), "93.184.216.34", SafeLocalOptions{})
	if err != nil || ip.String() != "93.184.216.34" {
		t.Fatalf("expected public IP allowed, got ip=%v err=%v", ip, err)
	}
}

func TestProxyServerDualProtocolRoutingAndAuth(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()

	httpTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Seen-Host", r.Host)
		_, _ = io.WriteString(w, "hello-via-bridge:"+r.URL.Path)
	}))
	defer httpTarget.Close()

	var routedUser atomic.Value
	srv := &ProxyServer{
		RequireAuth: false,
		Route: func(_ context.Context, user, pass string) (DialFunc, error) {
			routedUser.Store(user + ":" + pass)
			if user == "denied" {
				return nil, ErrProxyForbidden
			}
			return (&net.Dialer{Timeout: 5 * time.Second}).DialContext, nil
		},
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = srv.Serve(ctx, ln) }()

	// 1. SOCKS5H without auth (container default bridge path).
	socksDefault, err := WrapProxyDialer((&net.Dialer{}).DialContext, "socks5h://"+ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c1, err := socksDefault(ctx, "tcp", echoAddr)
	if err != nil {
		t.Fatalf("socks5h default dial failed: %v", err)
	}
	_, _ = io.WriteString(c1, "ping1")
	buf := make([]byte, 5)
	if _, err := io.ReadFull(c1, buf); err != nil || string(buf) != "ping1" {
		t.Fatalf("echo mismatch: %q (%v)", string(buf), err)
	}
	_ = c1.Close()
	if got := routedUser.Load(); got != ":" {
		t.Fatalf("expected empty user:pass, got %v", got)
	}

	// 2. SOCKS5H with username routing (e.g. socks5h://vpc-prod@127.0.0.1:1080).
	socksNamed, err := WrapProxyDialer((&net.Dialer{}).DialContext, "socks5h://vpc-prod:tok123@"+ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c2, err := socksNamed(ctx, "tcp", echoAddr)
	if err != nil {
		t.Fatalf("socks5h named dial failed: %v", err)
	}
	_, _ = io.WriteString(c2, "ping2")
	if _, err := io.ReadFull(c2, buf); err != nil || string(buf) != "ping2" {
		t.Fatalf("echo mismatch: %q (%v)", string(buf), err)
	}
	_ = c2.Close()
	if got := routedUser.Load(); got != "vpc-prod:tok123" {
		t.Fatalf("expected vpc-prod:tok123, got %v", got)
	}

	// 3. HTTP CONNECT with Basic auth on the exact same port.
	httpConnect, err := WrapProxyDialer((&net.Dialer{}).DialContext, "http://1.corp:secret@"+ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c3, err := httpConnect(ctx, "tcp", echoAddr)
	if err != nil {
		t.Fatalf("http connect dial failed: %v", err)
	}
	_, _ = io.WriteString(c3, "ping3")
	if _, err := io.ReadFull(c3, buf); err != nil || string(buf) != "ping3" {
		t.Fatalf("echo mismatch: %q (%v)", string(buf), err)
	}
	_ = c3.Close()
	if got := routedUser.Load(); got != "1.corp:secret" {
		t.Fatalf("expected 1.corp:secret, got %v", got)
	}

	// 4. Plain HTTP proxy request (GET http://target/check).
	proxyURL := "http://corp-web:p@" + ln.Addr().String()
	pURL, err := ValidateProxyURL(proxyURL)
	if err != nil {
		t.Fatal(err)
	}
	hc := &http.Client{Transport: &http.Transport{Proxy: http.ProxyURL(pURL)}}
	resp, err := hc.Get(httpTarget.URL + "/check")
	if err != nil {
		t.Fatalf("http forward proxy failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "hello-via-bridge:/check" {
		t.Fatalf("unexpected http forward response %d %q", resp.StatusCode, string(body))
	}

	// 5. RequireAuth rejects unauthenticated HTTP requests with 407.
	authSrv := &ProxyServer{
		RequireAuth: true,
		Route: func(_ context.Context, user, pass string) (DialFunc, error) {
			if user == "ok" && pass == "pw" {
				return (&net.Dialer{}).DialContext, nil
			}
			return nil, ErrProxyAuthRequired
		},
	}
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = authSrv.Serve(ctx, ln2) }()
	unauthDial, _ := WrapProxyDialer((&net.Dialer{}).DialContext, "http://"+ln2.Addr().String())
	if _, err := unauthDial(ctx, "tcp", echoAddr); err == nil || !strings.Contains(err.Error(), "407") {
		t.Fatalf("expected 407 rejection, got %v", err)
	}
}

func TestOpenChainOverProxyAndNodeReverseTunnel(t *testing.T) {
	echoAddr, stopEcho := startEchoServer(t)
	defer stopEcho()

	// Spin up a WebSocket server simulating Center's /api/v1/nodes/tunnel endpoint.
	clientCh := make(chan *TunnelClient, 1)
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		tc, err := NewTunnelClient(websocket.NetConn(r.Context(), ws, websocket.MessageBinary))
		if err != nil {
			_ = ws.CloseNow()
			return
		}
		clientCh <- tc
		tc.Wait()
	}))
	defer wsSrv.Close()

	// Node dials outbound WebSocket to Center and serves reverse dial requests.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")
	wsConn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_ = ServeNodeTunnel(ctx, websocket.NetConn(ctx, wsConn, websocket.MessageBinary), nil)
	}()

	var tc *TunnelClient
	select {
	case tc = <-clientCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for node tunnel client")
	}
	defer tc.Close()

	// Start a SOCKS5 proxy reachable from the node, then chain: node(7) -> proxy -> echo!
	proxySrv := &ProxyServer{
		Route: func(context.Context, string, string) (DialFunc, error) {
			return (&net.Dialer{}).DialContext, nil
		},
	}
	proxyLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = proxySrv.Serve(ctx, proxyLn) }()

	chain, err := OpenChain(ctx, []Hop{
		{Kind: HopNode, NodeID: 7},
		{Kind: HopProxy, ProxyURL: "socks5h://" + proxyLn.Addr().String()},
	}, OpenOptions{
		NodeDial: func(dctx context.Context, nodeID int64, network, addr string) (net.Conn, error) {
			if nodeID != 7 {
				return nil, errors.New("unexpected node id")
			}
			return tc.DialContext(dctx, network, addr)
		},
	})
	if err != nil {
		t.Fatalf("OpenChain failed: %v", err)
	}
	defer chain.Close()

	conn, err := chain.DialContext(ctx, "tcp", echoAddr)
	if err != nil {
		t.Fatalf("chained dial failed: %v", err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "tunnel-proxy-ok")
	got := make([]byte, len("tunnel-proxy-ok"))
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "tunnel-proxy-ok" {
		t.Fatalf("unexpected chained echo %q (%v)", string(got), err)
	}
}

func TestRelayHandshakeAndStreamMultiplex(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Simulate container side: write RelayMagic then open yamux client.
	go func() {
		_, _ = io.WriteString(b, RelayMagic)
		sess, err := yamux.Client(b, yamuxConfig())
		if err != nil {
			return
		}
		defer sess.Close()
		s, err := sess.OpenStream()
		if err != nil {
			return
		}
		_, _ = io.WriteString(s, "hi-host")
		buf := make([]byte, 7)
		_, _ = io.ReadFull(s, buf)
		_ = s.Close()
	}()

	if err := WaitRelayReady(ctx, a, 3*time.Second); err != nil {
		t.Fatalf("WaitRelayReady failed: %v", err)
	}
	gotCh := make(chan string, 1)
	go func() {
		_ = ServeRelayHost(ctx, a, func(_ context.Context, conn net.Conn) {
			defer conn.Close()
			buf := make([]byte, 7)
			if _, err := io.ReadFull(conn, buf); err == nil {
				gotCh <- string(buf)
				_, _ = io.WriteString(conn, "hi-cntr")
			}
		})
	}()
	select {
	case msg := <-gotCh:
		if msg != "hi-host" {
			t.Fatalf("unexpected relay message %q", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for relay stream")
	}
}

func TestHopResourceKindsTableDrivesFootholdCapability(t *testing.T) {
	// 能力只由表定: ssh 资源充当 ssh 跳也即能当立足点; 其余种类都不能, 因为没有资源种类充当 proxy 跳.
	if !ResourceServesHop(HopSSH, "ssh") || !ResourceServesHop(HopSSH, "SSH") {
		t.Fatalf("ssh resources must serve an ssh hop")
	}
	for _, k := range []string{"mysql", "postgresql", "redis", "aws", "alibaba-cloud", "s3", "other", ""} {
		if ResourceServesHop(HopSSH, k) {
			t.Fatalf("%q must not serve an ssh hop", k)
		}
		if ResourceServesHop(HopProxy, k) {
			t.Fatalf("%q must not serve a proxy hop", k)
		}
	}
	if len(HopResourceKinds[HopProxy]) != 0 {
		t.Fatalf("no resource kind serves a proxy hop today, got %v", HopResourceKinds[HopProxy])
	}
}

func TestValidTargetAddrRejectsInjectedHosts(t *testing.T) {
	for _, ok := range []string{"example.com:443", "10.0.0.1:80", "[::1]:22"} {
		if err := ValidTargetAddr(ok); err != nil {
			t.Fatalf("ValidTargetAddr(%q) = %v", ok, err)
		}
	}
	for _, bad := range []string{"example.com", "evil.com:80\r\nX-Injected: 1\r\n:80", "a b:80", "a\x00b:80", ":80"} {
		if err := ValidTargetAddr(bad); err == nil {
			t.Fatalf("ValidTargetAddr(%q) accepted", bad)
		}
	}
}
