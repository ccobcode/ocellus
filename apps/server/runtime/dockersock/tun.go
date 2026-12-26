package dockersock

import (
	"net/netip"
	"slices"

	"github.com/moby/moby/api/types/container"
)

// TunDevice 为容器内的 TUN 字符设备。
var TunDevice = container.DeviceMapping{PathOnHost: "/dev/net/tun", PathInContainer: "/dev/net/tun", CgroupPermissions: "rwm"}

// tunDNS 为 TUN 容器的 DNS 服务器：宿主机的解析器在网桥另一端通常不可达，改用公共解析器，查询同样经网桥发出。
var tunDNS = []netip.Addr{netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("8.8.8.8")}

// EnableTun 让无网卡容器可以挂接 TUN 网卡；网卡由宿主运行 ocellus-workspace tun-setup 建立，容器自身不具 NET_ADMIN。
// 经网桥建立连接可能较慢（如 Tor 首次建立电路），因此放宽解析器的等待时间。
func EnableTun(h *container.HostConfig) {
	h.Devices = append(h.Devices, TunDevice)
	h.DNS = tunDNS
	h.DNSOptions = []string{"timeout:15"}
}

// HasTun 报告容器是否带有 TUN 设备。
func HasTun(h *container.HostConfig) bool { return slices.Contains(h.Devices, TunDevice) }
