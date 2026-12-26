package dialer

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

var ErrTargetBlocked = errors.New("target address is blocked by host SSRF guard")

type SafeLocalOptions struct {
	AllowLoopback bool
	Lookup        func(ctx context.Context, host string) ([]netip.Addr, error)
}

var blockedLocalHostnames = map[string]bool{
	"localhost":                true,
	"localhost.localdomain":    true,
	"host.docker.internal":     true,
	"gateway.docker.internal":  true,
	"metadata.google.internal": true,
	"metadata.goog":            true,
	"metadata":                 true,
}

var (
	hostIPsMu    sync.Mutex
	hostIPsCache map[netip.Addr]bool
	hostIPsAt    time.Time

	alibabaMetadata = netip.MustParseAddr("100.100.100.200")
	awsIPv6Metadata = netip.MustParseAddr("fd00:ec2::254")
)

func hostInterfaceIPs() map[netip.Addr]bool {
	hostIPsMu.Lock()
	defer hostIPsMu.Unlock()
	if hostIPsCache != nil && time.Since(hostIPsAt) < 30*time.Second {
		return hostIPsCache
	}
	out := map[netip.Addr]bool{}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if addr, ok := netip.AddrFromSlice(n.IP); ok {
					out[addr.Unmap()] = true
				}
			}
		}
	}
	hostIPsCache = out
	hostIPsAt = time.Now()
	return out
}

// HostScoped 判定 ip 是否为仅单机有效的局部地址（回环，未指定，链路本地，组播，云元数据），返回类别名或空串。
func HostScoped(ip netip.Addr) string {
	ip = ip.Unmap()
	switch {
	case ip.IsUnspecified():
		return "unspecified address"
	case ip.IsLoopback():
		return "loopback address"
	case ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast():
		return "link-local or multicast address"
	case ip == alibabaMetadata || ip == awsIPv6Metadata:
		return "cloud metadata address"
	}
	return ""
}

func HostScopedName(host string) bool {
	h := strings.TrimSuffix(strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]")), ".")
	return blockedLocalHostnames[h] || strings.HasSuffix(h, ".localhost")
}

func HostScopedAddress(addr string) bool {
	s := strings.TrimSpace(addr)
	if strings.HasPrefix(strings.ToLower(s), "unix://") {
		return true
	}
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil {
		return HostScoped(ip) != ""
	}
	return HostScopedName(s)
}

// CheckLocalIP 拦截直连的局部地址与宿主机网卡地址（allowLoopback 为真时放行回环与宿主机网卡）。
func CheckLocalIP(ip netip.Addr, allowLoopback bool) error {
	ip = ip.Unmap()
	if !ip.IsValid() {
		return fmt.Errorf("%w: invalid IP", ErrTargetBlocked)
	}
	if kind := HostScoped(ip); kind != "" && !(allowLoopback && ip.IsLoopback()) {
		return fmt.Errorf("%w: %s %s", ErrTargetBlocked, kind, ip)
	}
	if !allowLoopback && hostInterfaceIPs()[ip] {
		return fmt.Errorf("%w: host interface address %s", ErrTargetBlocked, ip)
	}
	return nil
}

// CheckLocalHost 单次解析并校验全部结果 IP，返回首个通过校验的 IP 以防 DNS 重绑定。
func CheckLocalHost(ctx context.Context, host string, opts SafeLocalOptions) (netip.Addr, error) {
	h := strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
	if h == "" {
		return netip.Addr{}, fmt.Errorf("%w: empty host", ErrTargetBlocked)
	}
	if !opts.AllowLoopback && HostScopedName(h) {
		return netip.Addr{}, fmt.Errorf("%w: blocked host %s", ErrTargetBlocked, h)
	}
	if ip, err := netip.ParseAddr(h); err == nil {
		if err := CheckLocalIP(ip, opts.AllowLoopback); err != nil {
			return netip.Addr{}, err
		}
		return ip.Unmap(), nil
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = func(ctx context.Context, name string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", name)
		}
	}
	addrs, err := lookup(ctx, h)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("no IP addresses resolved for %s", h)
	}
	for _, a := range addrs {
		if err := CheckLocalIP(a, opts.AllowLoopback); err != nil {
			return netip.Addr{}, fmt.Errorf("%w: host %s resolved to blocked IP %s", ErrTargetBlocked, h, a.Unmap())
		}
	}
	return addrs[0].Unmap(), nil
}

// SafeLocalDial 包装 base 执行 SSRF 防护：禁止 unix 套接字，单次解析校验后直拨 IP 以防 DNS 重绑定。
func SafeLocalDial(base DialFunc, opts SafeLocalOptions) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "unix" {
			return nil, fmt.Errorf("%w: unix socket dialing is forbidden on the guarded direct dial", ErrTargetBlocked)
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid address %q: %w", addr, err)
		}
		ip, err := CheckLocalHost(ctx, host, opts)
		if err != nil {
			return nil, err
		}
		conn, err := base(ctx, network, net.JoinHostPort(ip.String(), port))
		return conn, markRefused(addr, err)
	}
}

// DialFirstHop 从本机直拨点链首跳，规则同 OpenChain 的首跳（见 pinFirstHop）。
func DialFirstHop(ctx context.Context, network, addr string) (net.Conn, error) {
	return pinFirstHop((&net.Dialer{Timeout: DefaultConnectTimeout, KeepAlive: 30 * time.Second}).DialContext)(ctx, network, addr)
}

// pinFirstHop 包装首跳直拨：域名单次解析、解析结果含本机局部或宿主机网卡地址即拒绝（防 DNS 重绑定），再按已校验 IP 依次拨号；
// 字面 IP 与显式本机名（localhost 等）为写入期已定的配置，原样拨号。
func pinFirstHop(base DialFunc) DialFunc {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil || network == "unix" {
			return base(ctx, network, addr)
		}
		if _, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil || HostScopedName(host) {
			return base(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		for _, ip := range ips {
			if err := CheckLocalIP(ip, false); err != nil {
				return nil, fmt.Errorf("%w: host %s resolved to blocked IP %s", ErrTargetBlocked, host, ip.Unmap())
			}
		}
		var lastErr error = fmt.Errorf("no IP addresses resolved for %s", host)
		for _, ip := range ips {
			conn, err := base(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}
