package rule

import (
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Exclusion 为标准化目标排除规则 (CIDR, IP 区间或域名/通配子域), 中心与节点共用匹配器.
type Exclusion struct {
	ID        int64      `json:"id,omitempty"`
	Kind      string     `json:"kind"` // cidr | ip_range | domain
	Pattern   string     `json:"pattern"`
	Category  string     `json:"category,omitempty"` // legal | infrastructure | custom
	Action    string     `json:"action"`             // all | survey | probe
	Reason    string     `json:"reason,omitempty"`
	Enabled   bool       `json:"enabled"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

const (
	ExclusionKindCIDR    = "cidr"
	ExclusionKindIPRange = "ip_range"
	ExclusionKindDomain  = "domain"

	ExclusionCategoryLegal          = "legal"
	ExclusionCategoryInfrastructure = "infrastructure"
	ExclusionCategoryCustom         = "custom"
)

var ExclusionCategories = []string{ExclusionCategoryLegal, ExclusionCategoryInfrastructure, ExclusionCategoryCustom}

// Action 决定拦截范围: all 拦截全部动作 (含登记, 浏览器, Expkit 与网桥测试), survey/probe 仅拦截对应动作.
const (
	ExclusionActionAll    = "all"
	ExclusionActionSurvey = "survey"
	ExclusionActionProbe  = "probe"
)

var ExclusionActions = []string{ExclusionActionAll, ExclusionActionSurvey, ExclusionActionProbe}

func NormalizeExclusionAction(raw string) (string, error) {
	a := strings.ToLower(strings.TrimSpace(raw))
	if a == "" {
		return ExclusionActionAll, nil
	}
	if !slices.Contains(ExclusionActions, a) {
		return "", fmt.Errorf("unsupported exclusion action %q (must be all, survey or probe)", raw)
	}
	return a, nil
}

// Stops 报告规则是否拦截 action (Action 为 all 或空串时拦截全部).
func (e Exclusion) Stops(action string) bool {
	return e.Action == ExclusionActionAll || e.Action == "" || e.Action == action
}

func NormalizeExclusionCategory(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if c == "" {
		return ExclusionCategoryCustom, nil
	}
	if !slices.Contains(ExclusionCategories, c) {
		return "", fmt.Errorf("unsupported exclusion category %q", raw)
	}
	return c, nil
}

func NormalizeExclusion(kind, rawPattern string) (normKind, normPattern string, err error) {
	k := strings.ToLower(strings.TrimSpace(kind))
	p := strings.TrimSpace(rawPattern)
	if p == "" {
		return "", "", fmt.Errorf("exclusion pattern is required")
	}
	if len(p) > 255 {
		return "", "", fmt.Errorf("exclusion pattern is too long (max 255 chars)")
	}

	if k == "" {
		k = detectExclusionKind(p)
	}
	switch k {
	case ExclusionKindCIDR:
		norm, err := normalizeCIDRPattern(p)
		if err != nil {
			return "", "", err
		}
		return ExclusionKindCIDR, norm, nil
	case ExclusionKindIPRange:
		norm, err := normalizeIPRangePattern(p)
		if err != nil {
			return "", "", err
		}
		return ExclusionKindIPRange, norm, nil
	case ExclusionKindDomain:
		norm, err := normalizeDomainPattern(p)
		if err != nil {
			return "", "", err
		}
		return ExclusionKindDomain, norm, nil
	default:
		return "", "", fmt.Errorf("unsupported exclusion kind %q (must be cidr, ip_range, or domain)", kind)
	}
}

func detectExclusionKind(p string) string {
	if strings.Contains(p, "/") {
		if _, err := netip.ParsePrefix(p); err == nil {
			return ExclusionKindCIDR
		}
	}
	if ip, err := netip.ParseAddr(strings.Trim(p, "[]")); err == nil && ip.Zone() == "" {
		return ExclusionKindCIDR
	}
	if left, right, ok := strings.Cut(p, "-"); ok {
		a, errA := netip.ParseAddr(strings.TrimSpace(left))
		b, errB := netip.ParseAddr(strings.TrimSpace(right))
		if errA == nil && errB == nil && a.Zone() == "" && b.Zone() == "" {
			return ExclusionKindIPRange
		}
	}
	return ExclusionKindDomain
}

func normalizeCIDRPattern(p string) (string, error) {
	if strings.Contains(p, "/") {
		pfx, err := netip.ParsePrefix(p)
		if err != nil {
			return "", fmt.Errorf("invalid CIDR %q: %w", p, err)
		}
		addr := pfx.Addr()
		if addr.Zone() != "" {
			return "", fmt.Errorf("CIDR %q must not include an IPv6 zone", p)
		}
		if addr.Is4In6() {
			bits := pfx.Bits() - 96
			if bits < 0 {
				return "", fmt.Errorf("invalid IPv4-mapped CIDR %q", p)
			}
			pfx = netip.PrefixFrom(addr.Unmap(), bits)
		}
		return pfx.Masked().String(), nil
	}
	ip, err := netip.ParseAddr(strings.Trim(p, "[]"))
	if err != nil || ip.Zone() != "" {
		return "", fmt.Errorf("invalid IP or CIDR %q", p)
	}
	ip = ip.Unmap()
	return netip.PrefixFrom(ip, ip.BitLen()).String(), nil
}

func normalizeIPRangePattern(p string) (string, error) {
	left, right, ok := strings.Cut(p, "-")
	if !ok {
		return "", fmt.Errorf("IP range %q must be formatted as start-end (e.g. 10.0.0.1-10.0.0.50)", p)
	}
	a, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(left), "[]"))
	if err != nil || a.Zone() != "" {
		return "", fmt.Errorf("invalid IP range start %q", left)
	}
	b, err := netip.ParseAddr(strings.Trim(strings.TrimSpace(right), "[]"))
	if err != nil || b.Zone() != "" {
		return "", fmt.Errorf("invalid IP range end %q", right)
	}
	a, b = a.Unmap(), b.Unmap()
	if a.Is4() != b.Is4() {
		return "", fmt.Errorf("IP range %q must use the same address family for start and end", p)
	}
	if a.Compare(b) > 0 {
		return "", fmt.Errorf("IP range start %s must not be greater than end %s", a, b)
	}
	return a.String() + "-" + b.String(), nil
}

func normalizeDomainPattern(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || u.Hostname() == "" {
			return "", fmt.Errorf("invalid domain pattern %q", raw)
		}
		s = u.Hostname()
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	wildcard := false
	switch {
	case strings.HasPrefix(s, "*."):
		wildcard = true
		s = strings.TrimPrefix(s, "*.")
	case strings.HasPrefix(s, "."):
		wildcard = true
		s = strings.TrimPrefix(s, ".")
	}
	if s == "" || strings.ContainsAny(s, "* /\\:@?&#") {
		return "", fmt.Errorf("invalid domain pattern %q", raw)
	}
	if ip, err := netip.ParseAddr(strings.Trim(s, "[]")); err == nil && ip.Zone() == "" {
		return "", fmt.Errorf("%q is an IP address; use kind=cidr or kind=ip_range instead", raw)
	}
	labels := strings.Split(s, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 || lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return "", fmt.Errorf("invalid domain label %q in %q", lbl, raw)
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_') {
				return "", fmt.Errorf("invalid character %q in domain pattern %q", c, raw)
			}
		}
	}
	// 精确域名须含点号; 通配规则允许顶级域 (如 *.gov).
	if !wildcard && len(labels) < 2 {
		return "", fmt.Errorf("exact domain %q must contain a dot (use *.%s to exclude a whole TLD)", raw, s)
	}
	if wildcard {
		return "*." + s, nil
	}
	return s, nil
}

type ipRangeEntry struct {
	start netip.Addr
	end   netip.Addr
	rule  Exclusion
}

type cidrEntry struct {
	prefix netip.Prefix
	rule   Exclusion
}

type domainSuffixEntry struct {
	suffix string // 不带 *. 的基域, 如 "gov.cn" 或 "gov"
	dot    string // "." + suffix
	rule   Exclusion
}

// ExclusionSet 为编译后的排除规则匹配器 (nil/零值不拦截任何目标), 按动作过滤命中.
type ExclusionSet struct {
	cidrs    []cidrEntry
	ranges   []ipRangeEntry
	exact    map[string]Exclusion
	suffixes []domainSuffixEntry
}

func CompileExclusionSet(rules []Exclusion, now time.Time) *ExclusionSet {
	if now.IsZero() {
		now = time.Now()
	}
	set := &ExclusionSet{
		exact: make(map[string]Exclusion),
	}
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
			continue
		}
		switch r.Kind {
		case ExclusionKindCIDR:
			pfx, err := netip.ParsePrefix(r.Pattern)
			if err != nil {
				continue
			}
			set.cidrs = append(set.cidrs, cidrEntry{prefix: pfx.Masked(), rule: r})
		case ExclusionKindIPRange:
			left, right, ok := strings.Cut(r.Pattern, "-")
			if !ok {
				continue
			}
			a, errA := netip.ParseAddr(left)
			b, errB := netip.ParseAddr(right)
			if errA != nil || errB != nil {
				continue
			}
			set.ranges = append(set.ranges, ipRangeEntry{start: a.Unmap(), end: b.Unmap(), rule: r})
		case ExclusionKindDomain:
			p := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(r.Pattern), "."))
			if strings.HasPrefix(p, "*.") {
				base := strings.TrimPrefix(p, "*.")
				if base != "" {
					set.suffixes = append(set.suffixes, domainSuffixEntry{suffix: base, dot: "." + base, rule: r})
				}
			} else if p != "" {
				set.exact[p] = r
			}
		}
	}
	return set
}

func (s *ExclusionSet) Len() int {
	if s == nil {
		return 0
	}
	return len(s.cidrs) + len(s.ranges) + len(s.exact) + len(s.suffixes)
}

func (s *ExclusionSet) MatchIP(ip netip.Addr, action string) (Exclusion, bool) {
	if s == nil || !ip.IsValid() {
		return Exclusion{}, false
	}
	ip = ip.Unmap()
	for _, c := range s.cidrs {
		if c.rule.Stops(action) && c.prefix.Contains(ip) {
			return c.rule, true
		}
	}
	for _, rg := range s.ranges {
		if rg.rule.Stops(action) && ip.Is4() == rg.start.Is4() && ip.Compare(rg.start) >= 0 && ip.Compare(rg.end) <= 0 {
			return rg.rule, true
		}
	}
	return Exclusion{}, false
}

func (s *ExclusionSet) MatchDomain(domain, action string) (Exclusion, bool) {
	if s == nil {
		return Exclusion{}, false
	}
	d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(domain), "."))
	if d == "" {
		return Exclusion{}, false
	}
	if r, ok := s.exact[d]; ok && r.Stops(action) {
		return r, true
	}
	for _, sf := range s.suffixes {
		if sf.rule.Stops(action) && (d == sf.suffix || strings.HasSuffix(d, sf.dot)) {
			return sf.rule, true
		}
	}
	return Exclusion{}, false
}

// ExtractExclusionHost 返回目标的首要主机 (URL 主机, 无 scheme 的 host[:port][/path] 主机或 <network.key>/<地址> 的地址部分).
func ExtractExclusionHost(raw string) string {
	if hosts := exclusionHosts(raw); len(hosts) > 0 {
		return hosts[0]
	}
	return ""
}

// exclusionHosts 列出目标可能指向的全部主机; 授权边界按任一命中即拦截, 宁严勿漏.
func exclusionHosts(raw string) []string {
	s := strings.TrimSpace(raw)
	if s == "" || strings.HasPrefix(strings.ToLower(s), "unix://") {
		return nil
	}
	norm := func(h string) string { return strings.TrimSuffix(strings.ToLower(strings.Trim(h, "[]")), ".") }
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return []string{norm(u.Hostname())}
		}
	}
	var out []string
	add := func(part string) {
		if h, port, err := net.SplitHostPort(part); err == nil {
			if n, err := strconv.Atoi(port); err != nil || n < 0 || n > 65535 {
				return
			}
			part = h
		} else if _, err := netip.ParseAddr(strings.Trim(part, "[]")); err != nil && strings.Contains(part, ":") {
			// 带冒号却非 host:port 或 IP, 为网络键 (vpc:..., local:host:1) 而非主机.
			return
		}
		if h := norm(part); h != "" && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	// 非公网主机键形如 private:office/10.0.1.5 或 local:host:1/192.168.1.2; 末段为 IP 时排在首位, 供 ExtractExclusionHost 展示.
	authority, _, hasPath := strings.Cut(s, "/")
	last := s[strings.LastIndex(s, "/")+1:]
	if _, err := netip.ParseAddr(strings.Trim(last, "[]")); hasPath && err == nil {
		add(last)
	}
	add(authority)
	if hasPath {
		add(last)
	}
	return out
}

func (s *ExclusionSet) Match(target, action string) (Exclusion, bool) {
	if s == nil || s.Len() == 0 {
		return Exclusion{}, false
	}
	for _, host := range exclusionHosts(target) {
		if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
			if m, ok := s.MatchIP(ip, action); ok {
				return m, true
			}
			continue
		}
		if m, ok := s.MatchDomain(host, action); ok {
			return m, true
		}
	}
	return Exclusion{}, false
}
