package dialer

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var defaultResourcePorts = map[string]int{
	"ssh":        22,
	"mysql":      3306,
	"postgresql": 5432,
	"redis":      6379,
	"mongodb":    27017,
}

func DefaultPort(kind string) int {
	return defaultResourcePorts[strings.ToLower(strings.TrimSpace(kind))]
}

// ResourceAddress 解析资源连接地址 (rawAddr 为空回退 fallbackHost, 缺省端口按 kind 补齐; unix:// 的 host 返回 127.0.0.1).
func ResourceAddress(kind, rawAddr, fallbackHost string) (host, port, normalized string) {
	s := strings.TrimSpace(rawAddr)
	if strings.HasPrefix(strings.ToLower(s), "unix://") {
		return "127.0.0.1", "", s
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return u.Hostname(), u.Port(), s
		}
	}
	if s == "" {
		s = strings.TrimSpace(fallbackHost)
	}
	if s == "" {
		return "", "", ""
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		h = strings.Trim(h, "[]")
		if p != "" {
			return h, p, net.JoinHostPort(h, p)
		}
		s = h
	}
	h := strings.Trim(s, "[]")
	if def := DefaultPort(kind); def > 0 {
		p := strconv.Itoa(def)
		return h, p, net.JoinHostPort(h, p)
	}
	return h, "", h
}

func PrivateAddress(addr string) bool {
	ip, err := netip.ParseAddr(strings.TrimSpace(addr))
	if err != nil {
		return false
	}
	ip = ip.Unmap()
	return ip.IsPrivate() || ip.IsLinkLocalUnicast()
}
