package main

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
)

// wire 以另一套协议栈充当容器内核，它的网卡就是 serveTun 读写的设备。
type wire struct {
	ctx  context.Context
	link *channel.Endpoint
	seen chan byte // serveTun 发回的各包的协议号
}

func (w wire) Read(p []byte) (int, error) {
	pkt := w.link.ReadContext(w.ctx)
	if pkt == nil {
		return 0, io.EOF
	}
	defer pkt.DecRef()
	v := pkt.ToView()
	defer v.Release()
	return copy(p, v.AsSlice()), nil
}

func (w wire) Write(p []byte) (int, error) {
	select {
	case w.seen <- p[9]:
	default:
	}
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(p)})
	defer pkt.DecRef()
	w.link.InjectInbound(ipv4.ProtocolNumber, pkt)
	return len(p), nil
}

type dialFunc func(addr string) (net.Conn, error)

func (f dialFunc) Dial(_, addr string) (net.Conn, error) { return f(addr) }

func container(t *testing.T, dial dialFunc) (*stack.Stack, wire) {
	t.Helper()
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	ctx, cancel := context.WithCancel(context.Background())
	w := wire{ctx, channel.New(64, tunMTU, ""), make(chan byte, 64)}
	if err := s.CreateNIC(1, w.link); err != nil {
		t.Fatal(err)
	}
	if err := s.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber,
		AddressWithPrefix: tcpip.AddrFrom4([4]byte{198, 18, 0, 1}).WithPrefix()}, stack.AddressProperties{}); err != nil {
		t.Fatal(err)
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: 1}})
	done := make(chan struct{})
	go func() { defer close(done); _ = serveTun(w, dial) }()
	t.Cleanup(func() { cancel(); <-done; s.Destroy() })
	return s, w
}

func at(a, b, c, d byte, port uint16) tcpip.FullAddress {
	return tcpip.FullAddress{NIC: 1, Addr: tcpip.AddrFrom4([4]byte{a, b, c, d}), Port: port}
}

// 容器里的连接如实反映目标：目标接通之前不算连上，目标拒绝才是拒绝，途中失败没有应答；ping，其他 UDP 与其他 IP 协议都不代答。
func TestTunConnectsOnlyWhenTheTargetDoes(t *testing.T) {
	answer := make(chan struct{})
	s, w := container(t, func(addr string) (net.Conn, error) {
		switch addr {
		case "203.0.113.1:80":
			<-answer
			here, there := net.Pipe()
			go func() { _, _ = io.Copy(there, there) }()
			return here, nil
		case "203.0.113.1:81":
			return nil, errors.New("socks connect tcp relay->203.0.113.1:81: unknown error connection refused")
		}
		return nil, errors.New("socks connect: unknown error host unreachable")
	})
	dial := func(to tcpip.FullAddress, limit time.Duration) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		return gonet.DialContextTCP(ctx, s, to, ipv4.ProtocolNumber)
	}
	if _, err := dial(at(203, 0, 113, 1, 80), 300*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("connected before the target answered: %v", err)
	}
	close(answer)
	conn, err := dial(at(203, 0, 113, 1, 80), 5*time.Second)
	if err != nil {
		t.Fatalf("the target answered: %v", err)
	}
	defer conn.Close()
	_, _ = conn.Write([]byte("ping"))
	got := make([]byte, 4)
	if _, err := io.ReadFull(conn, got); err != nil || string(got) != "ping" {
		t.Fatalf("echo = %q, %v", got, err)
	}
	if _, err := dial(at(203, 0, 113, 1, 81), 5*time.Second); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Fatalf("the target refused, got %v", err)
	}
	if _, err := dial(at(203, 0, 113, 1, 82), 300*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a failure on the way must not look like an answer: %v", err)
	}

	for len(w.seen) > 0 {
		<-w.seen
	}
	for _, proto := range []tcpip.TransportProtocolNumber{header.ICMPv4ProtocolNumber, 132 /* SCTP */} {
		raw := make([]byte, 28)
		header.IPv4(raw).Encode(&header.IPv4Fields{TotalLength: 28, TTL: 64, Protocol: uint8(proto),
			SrcAddr: tcpip.AddrFrom4([4]byte{198, 18, 0, 1}), DstAddr: tcpip.AddrFrom4([4]byte{203, 0, 113, 1})})
		header.IPv4(raw).SetChecksum(^header.IPv4(raw).CalculateChecksum())
		icmp := header.ICMPv4(raw[20:])
		icmp.SetType(header.ICMPv4Echo)
		icmp.SetChecksum(header.ICMPv4Checksum(icmp, 0))
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(raw)})
		var pkts stack.PacketBufferList
		pkts.PushBack(pkt)
		if n, err := w.link.WritePackets(pkts); n != 1 || err != nil {
			t.Fatalf("send IP protocol %d: %d, %v", proto, n, err)
		}
		pkt.DecRef()
	}
	probe := at(203, 0, 113, 1, 443)
	quic, err := gonet.DialUDP(s, nil, &probe, ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer quic.Close()
	_, _ = quic.Write([]byte("ping"))
	timeout := time.After(300 * time.Millisecond)
	for {
		select {
		case proto := <-w.seen:
			if proto == uint8(header.ICMPv4ProtocolNumber) || proto == uint8(header.UDPProtocolNumber) {
				t.Fatalf("the tunnel answered on the target's behalf (IP protocol %d)", proto)
			}
			continue
		case <-timeout:
		}
		break
	}
}

// DNS 查询改走 TCP 到原来的服务器；.onion 得到占位地址，连接时还原成名称交给网桥。
func TestTunResolvesOverTheBridge(t *testing.T) {
	dialed := make(chan string, 8)
	s, _ := container(t, func(addr string) (net.Conn, error) {
		if addr == "8.8.8.8:53" {
			return nil, errors.New("socks connect: unknown error host unreachable")
		}
		dialed <- addr
		here, there := net.Pipe()
		go func() {
			defer there.Close()
			var size [2]byte
			for {
				if _, err := io.ReadFull(there, size[:]); err != nil {
					return
				}
				msg := make([]byte, int(size[0])<<8|int(size[1]))
				if _, err := io.ReadFull(there, msg); err != nil {
					return
				}
				var m dnsmessage.Message
				if m.Unpack(msg) != nil {
					return
				}
				m.Response = true
				for range 40 { // 超过 512 字节，不带 EDNS 的客户端应收到截断应答
					m.Answers = append(m.Answers, dnsmessage.Resource{
						Header: dnsmessage.ResourceHeader{Name: m.Questions[0].Name, Class: dnsmessage.ClassINET},
						Body:   &dnsmessage.AResource{A: [4]byte{203, 0, 113, 9}}})
				}
				out, _ := m.Pack()
				_, _ = there.Write(append([]byte{byte(len(out) >> 8), byte(len(out))}, out...))
			}
		}()
		return here, nil
	})
	flow := func(server tcpip.FullAddress) net.Conn {
		conn, err := gonet.DialUDP(s, nil, &server, ipv4.ProtocolNumber)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	conn := flow(at(9, 9, 9, 9, 53))
	ask := func(name string, edns bool) dnsmessage.Message {
		t.Helper()
		q := dnsmessage.Message{Header: dnsmessage.Header{ID: 7, RecursionDesired: true},
			Questions: []dnsmessage.Question{{Name: dnsmessage.MustNewName(name), Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET}}}
		if edns {
			var h dnsmessage.ResourceHeader
			_ = h.SetEDNS0(4096, 0, false)
			q.Additionals = []dnsmessage.Resource{{Header: h, Body: &dnsmessage.OPTResource{}}}
		}
		out, err := q.Pack()
		if err != nil {
			t.Fatal(err)
		}
		_, _ = conn.Write(out)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var m dnsmessage.Message
		if err := m.Unpack(buf[:n]); err != nil || m.ID != 7 {
			t.Fatalf("%s: answer %+v, %v", name, m, err)
		}
		return m
	}
	if m := ask("example.com.", true); len(m.Answers) != 40 || m.Truncated {
		t.Fatalf("an EDNS client takes the whole answer, got %d records (truncated %v)", len(m.Answers), m.Truncated)
	}
	if m := ask("example.com.", false); !m.Truncated || len(m.Answers) != 0 {
		t.Fatalf("a plain client gets a truncated answer, got %d records (truncated %v)", len(m.Answers), m.Truncated)
	}
	if got := <-dialed; got != "9.9.9.9:53" || len(dialed) != 0 {
		t.Fatalf("queries go to the client's own server over one connection: %s, %d more", got, len(dialed))
	}
	working := conn
	conn = flow(at(8, 8, 8, 8, 53))
	if m := ask("example.com.", false); m.RCode != dnsmessage.RCodeServerFailure {
		t.Fatalf("a server the bridge cannot reach fails at once, got %v", m.RCode)
	}
	conn = working
	m := ask("Abc.ONION.", false)
	if len(m.Answers) != 1 {
		t.Fatalf(".onion answer = %+v", m)
	}
	a := m.Answers[0].Body.(*dnsmessage.AResource).A
	web, err := gonet.DialTCP(s, at(a[0], a[1], a[2], a[3], 80), ipv4.ProtocolNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	if got := <-dialed; got != "abc.onion:80" {
		t.Fatalf("the bridge gets %s, want the .onion name", got)
	}
}
