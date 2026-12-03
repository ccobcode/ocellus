package scanner

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"time"
)

type Records struct {
	A     []string
	AAAA  []string
	CNAME []string
}

// cnameTimeout 限制 CNAME 查询耗时, 避免 /etc/hosts 条目在 DNS 中缺失时阻塞解析.
const cnameTimeout = 3 * time.Second

// Resolve 经系统解析器并发查 A/AAAA 与 CNAME; 域名不存在 (IsNotFound) 返回空结果, 解析器故障返回错误.
func Resolve(ctx context.Context, domain string) (Records, error) {
	r := Records{A: []string{}, AAAA: []string{}, CNAME: []string{}}
	cctx, cancel := context.WithTimeout(ctx, cnameTimeout)
	defer cancel()
	canonical := make(chan string, 1)
	go func() {
		name, err := net.DefaultResolver.LookupCNAME(cctx, domain)
		if err != nil {
			name = ""
		}
		canonical <- strings.TrimSuffix(strings.ToLower(name), ".")
	}()

	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", domain)
	if err != nil {
		if dnsErr, ok := errors.AsType[*net.DNSError](err); ok && dnsErr.IsNotFound {
			return r, nil
		}
		return r, err
	}
	for _, a := range addrs {
		a = a.Unmap().WithZone("")
		if a.Is4() {
			r.A = append(r.A, a.String())
		} else {
			r.AAAA = append(r.AAAA, a.String())
		}
	}
	r.A, r.AAAA = slices.Compact(slices.Sorted(slices.Values(r.A))), slices.Compact(slices.Sorted(slices.Values(r.AAAA)))
	if name := <-canonical; name != "" && name != strings.TrimSuffix(strings.ToLower(domain), ".") {
		r.CNAME = append(r.CNAME, name)
	}
	return r, nil
}
