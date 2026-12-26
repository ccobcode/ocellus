package main

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/net/dns/dnsmessage"
	"golang.org/x/net/proxy"
	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/header"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"
	"gvisor.dev/gvisor/pkg/waiter"
)

const (
	tunMTU      = 1500
	tunNIC      = tcpip.NICID(1)
	maxPending  = 1024 // 同时等待目标应答的连接数，超出的 SYN 丢弃，由内核重传
	dnsIdle     = 30 * time.Second
	dnsPlainMax = 512 // 查询未带 EDNS 时的应答上限（RFC 1035）
)

// onionNet 为 .onion 名称分配的占位地址段（RFC 2544 测试网段），只在本容器内有意义。
var onionNet = netip.MustParsePrefix("198.19.0.0/16")

// tun 把网卡收到的 TCP 连接与 DNS 查询转交网桥。目标接通后才应答 SYN，被目标拒绝则回 RST，其余失败不应答：
// 扫描工具看到的开放、关闭与无应答与目标的实际状态一致。
// 网桥只承载 TCP：其余 UDP 与 ICMP 丢弃，不代目标应答；IPv6 没有路由。
type tun struct {
	dial proxy.Dialer

	mu     sync.Mutex
	onions map[string]netip.Addr
	names  map[netip.Addr]string
	next   int // 下一个占位地址的序号
}

// serveTun 在 dev（每次读写一个 IP 包）上运行用户态协议栈，直到读取失败。
func serveTun(dev io.ReadWriter, dial proxy.Dialer) error {
	t := &tun{dial: dial, onions: map[string]netip.Addr{}, names: map[netip.Addr]string{}}
	link := channel.New(maxPending, tunMTU, "")
	s := stack.New(stack.Options{
		NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
		TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocol, udp.NewProtocol},
	})
	defer s.Destroy()
	if err := s.CreateNIC(tunNIC, link); err != nil {
		return errors.New(err.String())
	}
	// 目标是任意地址：混杂模式收下全部包，并允许以目标地址应答。
	if err := errors.Join(tcpipErr(s.SetPromiscuousMode(tunNIC, true)), tcpipErr(s.SetSpoofing(tunNIC, true))); err != nil {
		return err
	}
	s.SetRouteTable([]tcpip.Route{{Destination: header.IPv4EmptySubnet, NIC: tunNIC}})
	s.SetTransportProtocolHandler(tcp.ProtocolNumber, tcp.NewForwarder(s, 0, maxPending, t.tcp).HandlePacket)
	s.SetTransportProtocolHandler(udp.ProtocolNumber, udp.NewForwarder(s, t.udp).HandlePacket)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		for {
			pkt := link.ReadContext(ctx)
			if pkt == nil {
				return
			}
			v := pkt.ToView()
			_, _ = dev.Write(v.AsSlice())
			v.Release()
			pkt.DecRef()
		}
	}()

	buf := make([]byte, 1<<16)
	for {
		n, err := dev.Read(buf)
		if err != nil {
			return err
		}
		// 只送入 TCP 与 UDP：其余协议由协议栈处理时，会代目标回协议不可达。
		if ip := header.IPv4(buf[:n]); n < header.IPv4MinimumSize || buf[0]>>4 != 4 ||
			(ip.TransportProtocol() != tcp.ProtocolNumber && ip.TransportProtocol() != udp.ProtocolNumber) {
			continue
		}
		pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(buf[:n])})
		link.InjectInbound(ipv4.ProtocolNumber, pkt)
		pkt.DecRef()
	}
}

func tcpipErr(err tcpip.Error) error {
	if err == nil {
		return nil
	}
	return errors.New(err.String())
}

func (t *tun) tcp(r *tcp.ForwarderRequest) {
	id := r.ID()
	up, err := t.dial.Dial("tcp", net.JoinHostPort(t.host(id.LocalAddress), strconv.Itoa(int(id.LocalPort))))
	if err != nil {
		r.Complete(answered(err))
		return
	}
	var wq waiter.Queue
	ep, terr := r.CreateEndpoint(&wq)
	r.Complete(false)
	if terr != nil {
		_ = up.Close()
		return
	}
	splice(gonet.NewTCPConn(&wq, ep), up)
}

// answered 报告拨号失败是否为明确答复：目标拒绝（SOCKS5 应答 0x05），或宿主按规则不放行（0x02）。
func answered(err error) bool {
	return strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), "not allowed by ruleset")
}

func (t *tun) udp(r *udp.ForwarderRequest) bool {
	id := r.ID()
	if id.LocalPort != 53 {
		return true
	}
	var wq waiter.Queue
	ep, err := r.CreateEndpoint(&wq)
	if err != nil {
		return true
	}
	go t.dns(gonet.NewUDPConn(&wq, ep), net.JoinHostPort(id.LocalAddress.String(), "53"))
	return true
}

// dns 将同一 UDP 流上的查询改用 TCP 经网桥发往原来的 DNS 服务器（RFC 7766），.onion 在本地答复占位地址。
func (t *tun) dns(q net.Conn, server string) {
	defer q.Close()
	var up net.Conn
	var limit atomic.Int64
	buf := make([]byte, 1<<16)
	for {
		_ = q.SetReadDeadline(time.Now().Add(dnsIdle))
		n, err := q.Read(buf)
		if err != nil {
			break
		}
		reply, size := t.query(buf[:n])
		if reply != nil {
			_, _ = q.Write(reply)
			continue
		}
		limit.Store(int64(size))
		if up == nil {
			if up, err = t.dial.Dial("tcp", server); err != nil {
				// 网桥不通时立即答复失败，解析器无需等到超时。
				_, _ = q.Write(bare(buf[:n], func(h *dnsmessage.Header) { h.Response, h.RCode = true, dnsmessage.RCodeServerFailure }))
				return
			}
			defer up.Close()
			go func(up net.Conn) {
				defer q.Close()
				for {
					var size [2]byte
					if _, err := io.ReadFull(up, size[:]); err != nil {
						return
					}
					msg := make([]byte, binary.BigEndian.Uint16(size[:]))
					if _, err := io.ReadFull(up, msg); err != nil {
						return
					}
					if int64(len(msg)) > limit.Load() {
						// 客户端收到截断应答后改用 TCP 重查。
						msg = bare(msg, func(h *dnsmessage.Header) { h.Truncated = true })
					}
					_, _ = q.Write(msg)
				}
			}(up)
		}
		if _, err := up.Write(append(binary.BigEndian.AppendUint16(nil, uint16(n)), buf[:n]...)); err != nil {
			return
		}
	}
}

// query 解析一条 DNS 查询：.onion 返回本地答复，其余返回客户端可接收的 UDP 应答大小。
func (t *tun) query(msg []byte) (reply []byte, size int) {
	size = dnsPlainMax
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil {
		return nil, size
	}
	qs, err := p.AllQuestions()
	if err != nil {
		return nil, size
	}
	if len(qs) == 1 {
		if name := strings.TrimSuffix(strings.ToLower(qs[0].Name.String()), "."); strings.HasSuffix(name, ".onion") {
			out := dnsmessage.Message{Header: dnsmessage.Header{ID: h.ID, Response: true, RecursionDesired: h.RecursionDesired, RecursionAvailable: true}, Questions: qs}
			if qs[0].Type == dnsmessage.TypeA {
				out.Answers = []dnsmessage.Resource{{
					Header: dnsmessage.ResourceHeader{Name: qs[0].Name, Class: dnsmessage.ClassINET, TTL: 60},
					Body:   &dnsmessage.AResource{A: t.onion(name).As4()},
				}}
			}
			reply, _ = out.Pack()
			return reply, size
		}
	}
	if p.SkipAllAnswers() != nil || p.SkipAllAuthorities() != nil {
		return nil, size
	}
	for {
		h, err := p.AdditionalHeader()
		if err != nil {
			return nil, size
		}
		if h.Type == dnsmessage.TypeOPT {
			return nil, max(size, int(h.Class))
		}
		if p.SkipAdditional() != nil {
			return nil, size
		}
	}
}

// bare 返回只保留问题部分的报文，头部经 edit 修改；无法解析时原样返回。
func bare(msg []byte, edit func(*dnsmessage.Header)) []byte {
	var p dnsmessage.Parser
	h, err := p.Start(msg)
	if err != nil {
		return msg
	}
	qs, _ := p.AllQuestions()
	edit(&h)
	out, err := (&dnsmessage.Message{Header: h, Questions: qs}).Pack()
	if err != nil {
		return msg
	}
	return out
}

// onion 返回 .onion 名称的占位地址。
// ponytail：地址段用完（6 万余个名称）后从头覆盖，容器重启即清空。
func (t *tun) onion(name string) netip.Addr {
	t.mu.Lock()
	defer t.mu.Unlock()
	if a, ok := t.onions[name]; ok {
		return a
	}
	b := onionNet.Addr().As4()
	binary.BigEndian.PutUint16(b[2:], uint16(t.next%0xfffe+1))
	t.next++
	a := netip.AddrFrom4(b)
	delete(t.onions, t.names[a])
	t.onions[name], t.names[a] = a, name
	return a
}

// host 返回拨号用的主机：占位地址还原为 .onion 名称，由网桥出口解析。
func (t *tun) host(a tcpip.Address) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if name, ok := t.names[netip.AddrFrom4(a.As4())]; ok {
		return name
	}
	return a.String()
}

// relayDialer 经宿主中继的 SOCKS5 拨号；bridge 非空时点名网桥，否则走组织默认网桥。
func relayDialer(open func() (net.Conn, error), bridge string) (proxy.Dialer, error) {
	var auth *proxy.Auth
	if bridge != "" {
		auth = &proxy.Auth{User: bridge}
	}
	return proxy.SOCKS5("tcp", "relay", auth, streamDialer(open))
}

type streamDialer func() (net.Conn, error)

func (d streamDialer) Dial(string, string) (net.Conn, error) { return d() }
