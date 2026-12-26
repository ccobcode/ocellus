package browser

import (
	"context"
	"encoding/binary"
	"fmt"
	"net"
	"strings"

	"golang.org/x/net/dns/dnsmessage"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/rule"
)

type RelayBridges interface {
	Bridges
	DialForOrg(ctx context.Context, orgID int64, bridgeRef, network, addr string) (net.Conn, error)
}

type ExclusionMatcher interface {
	MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error)
}

// NewRelay 返回浏览器容器出网中继处理函数：校验指定网桥可用性（失败关闭），并在拨号前校验目标主机名，拨通后校验远端 IP 是否命中组织排除规则。
// TUN 容器自行解析域名后按 IP 连接，因此 DNS 查询的名称同样校验。
func NewRelay(orgs ExclusionMatcher, bridges RelayBridges) func(ctx context.Context, orgID int64, conn net.Conn) {
	return func(ctx context.Context, orgID int64, conn net.Conn) {
		srv := &dialer.ProxyServer{
			Route: func(rctx context.Context, user, _ string) (dialer.DialFunc, error) {
				ref := strings.TrimSpace(user)
				if ref != "" {
					b, found, err := bridges.Ref(rctx, orgID, ref)
					if err != nil {
						return nil, err
					}
					if !found || !b.Enabled {
						return nil, fmt.Errorf("%w: bridge #%s is deleted or disabled", dialer.ErrProxyForbidden, ref)
					}
				}
				return func(dctx context.Context, network, addr string) (net.Conn, error) {
					host, port, err := net.SplitHostPort(addr)
					if err != nil {
						host = addr
					}
					if err := relayGate(dctx, orgs, orgID, host); err != nil {
						return nil, err
					}
					c, err := bridges.DialForOrg(dctx, orgID, ref, network, addr)
					if err != nil {
						return nil, err
					}
					if ta, ok := c.RemoteAddr().(*net.TCPAddr); ok && len(ta.IP) > 0 && !ta.IP.IsUnspecified() && ta.IP.String() != host {
						if err := relayGate(dctx, orgs, orgID, ta.IP.String()); err != nil {
							_ = c.Close()
							return nil, err
						}
					}
					if port == "53" {
						return &dnsGate{Conn: c, check: func(name string) error { return relayGate(ctx, orgs, orgID, name) }}, nil
					}
					return c, nil
				}, nil
			},
		}
		srv.ServeConn(ctx, conn)
	}
}

// dnsGate 校验经 TCP 发往 DNS 服务器的查询名，命中排除规则或无法解析的报文使连接中断。
type dnsGate struct {
	net.Conn
	check func(name string) error
	buf   []byte
}

func (g *dnsGate) Write(p []byte) (int, error) {
	g.buf = append(g.buf, p...)
	for len(g.buf) >= 2 {
		end := 2 + int(binary.BigEndian.Uint16(g.buf))
		if len(g.buf) < end {
			break
		}
		var m dnsmessage.Parser
		if _, err := m.Start(g.buf[2:end]); err != nil {
			return 0, err
		}
		qs, err := m.AllQuestions()
		if err != nil {
			return 0, err
		}
		for _, q := range qs {
			if err := g.check(strings.TrimSuffix(q.Name.String(), ".")); err != nil {
				return 0, err
			}
		}
		if _, err := g.Conn.Write(g.buf[:end]); err != nil {
			return 0, err
		}
		g.buf = g.buf[end:]
	}
	return len(p), nil
}

// CloseWrite 透传半关闭：客户端发完查询先关写端时仍能读到应答。
func (g *dnsGate) CloseWrite() error {
	if cw, ok := g.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return g.Conn.Close()
}

func relayGate(ctx context.Context, orgs ExclusionMatcher, orgID int64, host string) error {
	m, err := orgs.MatchExclusion(ctx, orgID, rule.ExclusionActionAll, host)
	if err != nil {
		return err
	}
	if m != nil {
		return fmt.Errorf("%w: %s matches the %s exclusion %q of organization %d", dialer.ErrProxyForbidden, host, m.Kind, m.Pattern, orgID)
	}
	return nil
}
