package asset

import (
	"net"
	"net/netip"
	"sync"

	"github.com/projectdiscovery/cdncheck"
)

var cdnClient = sync.OnceValue(cdncheck.New)

// CheckCDN 基于 cdncheck 本地网段识别 IP 归属的 CDN, WAF 或云厂商 (不发网络请求).
func CheckCDN(ip netip.Addr) (kind, provider string) {
	matched, value, itemType, err := cdnClient().Check(net.IP(ip.Unmap().AsSlice()))
	if err != nil || !matched {
		return "", ""
	}
	return itemType, value
}
