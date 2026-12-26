package dialer

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
)

// 直连出口上目标的拒绝同样回 0x05，按域名连接时也按原目标核对。
func TestADirectDialReportsTheTargetsRefusal(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	_ = ln.Close()
	dial := SafeLocalDial((&net.Dialer{}).DialContext, SafeLocalOptions{
		AllowLoopback: true,
		Lookup: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		},
	})
	for _, host := range []string{"127.0.0.1", "closed.example"} {
		target := net.JoinHostPort(host, port)
		_, err := dial(context.Background(), "tcp", target)
		if got := socks5ReplyCode(err, target); got != 0x05 {
			t.Errorf("%s: reply 0x%02x, want 0x05 (%v)", target, got, err)
		}
	}
}

// TestOnlyTheTargetsOwnRefusalIsReportedAsRefused：中继只在目标自身拒绝时回 0x05；代理连不上，或代理报告别的故障，都不能让容器以为端口关闭。
func TestOnlyTheTargetsOwnRefusalIsReportedAsRefused(t *testing.T) {
	const target = "203.0.113.1:81"
	refusing := func(code byte) string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				buf := make([]byte, 64)
				_, _ = io.ReadFull(c, buf[:3])
				_, _ = c.Write([]byte{5, 0})
				_, _ = io.ReadFull(c, buf[:10])
				writeSOCKS5Reply(c, code)
				_ = c.Close()
			}
		}()
		return "socks5h://" + ln.Addr().String()
	}
	gone, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	down := "socks5h://" + gone.Addr().String()
	_ = gone.Close()

	for name, c := range map[string]struct {
		hops []Hop
		want byte
	}{
		"the target refuses":            {[]Hop{{Kind: HopProxy, ProxyURL: refusing(0x05)}}, 0x05},
		"the target does not answer":    {[]Hop{{Kind: HopProxy, ProxyURL: refusing(0x04)}}, 0x04},
		"the proxy is down":             {[]Hop{{Kind: HopProxy, ProxyURL: down}}, 0x04},
		"the first proxy refuses a hop": {[]Hop{{Kind: HopProxy, ProxyURL: refusing(0x05)}, {Kind: HopProxy, ProxyURL: down}}, 0x04},
		"the node's target refuses":     {[]Hop{{Kind: HopNode, NodeID: 1}}, 0x05},
		"the proxy behind a node is down": {
			[]Hop{{Kind: HopNode, NodeID: 1}, {Kind: HopProxy, ProxyURL: down}}, 0x04},
	} {
		chain, err := OpenChain(context.Background(), c.hops, OpenOptions{NodeDial: func(_ context.Context, _ int64, _, addr string) (net.Conn, error) {
			return nil, errors.New("dial tcp " + addr + ": connect: connection refused")
		}})
		if err != nil {
			t.Fatal(err)
		}
		_, err = chain.DialContext(context.Background(), "tcp", target)
		if got := socks5ReplyCode(err, target); got != c.want {
			t.Errorf("%s: reply 0x%02x, want 0x%02x (%v)", name, got, c.want, err)
		}
		_ = chain.Close()
	}
}
