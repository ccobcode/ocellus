package browser

import (
	"context"
	"fmt"
	"net"
	"strings"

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

// NewRelay 返回浏览器容器出网中继处理函数: 校验指定网桥可用性 (失败关闭), 并在拨号前校验目标主机名, 拨通后校验远端 IP 是否命中组织排除规则.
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
					host, _, err := net.SplitHostPort(addr)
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
					return c, nil
				}, nil
			},
		}
		srv.ServeConn(ctx, conn)
	}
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
