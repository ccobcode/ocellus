package main

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

// metadataNets 为云元数据与链路本地网段，与宿主直连 SSRF 防护（dialer.SafeLocalDial）一致。
var metadataNets = []string{"169.254.0.0/16", "100.100.100.200/32", "fd00:ec2::254/128"}

// block 为参数地址，云元数据网段，默认网关（IPv4 与 IPv6）及 Docker 宿主域名添加不可达路由以隔离宿主机。
// 由宿主在共享容器网络命名空间且仅具 CAP_NET_ADMIN 的一次性辅助容器内运行，容器内普通进程无法撤销。
// 内核未启用 IPv6（无 /proc/net/if_inet6）时容器无从发出 IPv6 流量，跳过 IPv6 目标。
func block(args []string) error {
	var dsts []*net.IPNet
	for _, a := range append(args, metadataNets...) {
		if _, n, err := net.ParseCIDR(a); err == nil {
			dsts = append(dsts, n)
			continue
		}
		ip := net.ParseIP(a)
		if ip == nil {
			return fmt.Errorf("not an IP address or network: %q", a)
		}
		dsts = append(dsts, hostNet(ip))
	}
	for _, gw := range defaultGateways() {
		dsts = append(dsts, hostNet(gw))
	}
	for _, name := range []string{"host.docker.internal", "gateway.docker.internal"} {
		if ips, err := net.LookupIP(name); err == nil {
			for _, ip := range ips {
				dsts = append(dsts, hostNet(ip))
			}
		}
	}
	_, err := os.Stat("/proc/net/if_inet6")
	ipv6 := err == nil
	for _, dst := range dsts {
		if dst.IP.IsLoopback() || dst.IP.IsUnspecified() || (!ipv6 && dst.IP.To4() == nil) {
			continue
		}
		if err := setRoute(dst, unix.RTN_UNREACHABLE, 0); err != nil {
			return fmt.Errorf("block %s: %w", dst, err)
		}
	}
	return nil
}

func hostNet(ip net.IP) *net.IPNet {
	if v4 := ip.To4(); v4 != nil {
		return &net.IPNet{IP: v4, Mask: net.CIDRMask(32, 32)}
	}
	return &net.IPNet{IP: ip.To16(), Mask: net.CIDRMask(128, 128)}
}

// defaultGateways 读取 IPv4（/proc/net/route、小端十六进制）与 IPv6（/proc/net/ipv6_route）默认路由的下一跳。
func defaultGateways() []net.IP {
	var out []net.IP
	scan("/proc/net/route", func(fields []string) {
		if len(fields) < 3 || fields[1] != "00000000" {
			return
		}
		if b, err := hex.DecodeString(fields[2]); err == nil && len(b) == 4 {
			out = append(out, net.IPv4(b[3], b[2], b[1], b[0]))
		}
	})
	scan("/proc/net/ipv6_route", func(fields []string) {
		if len(fields) < 5 || fields[1] != "00" || strings.Trim(fields[0], "0") != "" {
			return
		}
		if b, err := hex.DecodeString(fields[4]); err == nil && len(b) == net.IPv6len {
			if ip := net.IP(b); !ip.IsUnspecified() {
				out = append(out, ip)
			}
		}
	})
	return out
}

func scan(path string, line func([]string)) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line(strings.Fields(sc.Text()))
	}
}

// setRoute 经 netlink 替换或添加一条路由（等效 ip route replace）；oif 为出口网卡编号，0 表示不指定。
func setRoute(to *net.IPNet, kind byte, oif int) error {
	family, dst := unix.AF_INET, to.IP.To4()
	if dst == nil {
		family, dst = unix.AF_INET6, to.IP.To16()
	}
	ones, _ := to.Mask.Size()
	fd, err := unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW|unix.SOCK_CLOEXEC, unix.NETLINK_ROUTE)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	attr := make([]byte, unix.SizeofRtAttr+len(dst))
	binary.NativeEndian.PutUint16(attr[0:], uint16(len(attr)))
	binary.NativeEndian.PutUint16(attr[2:], unix.RTA_DST)
	copy(attr[unix.SizeofRtAttr:], dst)
	if oif > 0 {
		attr = binary.NativeEndian.AppendUint16(attr, unix.SizeofRtAttr+4)
		attr = binary.NativeEndian.AppendUint16(attr, unix.RTA_OIF)
		attr = binary.NativeEndian.AppendUint32(attr, uint32(oif))
	}
	rt := []byte{byte(family), byte(ones), 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_STATIC, unix.RT_SCOPE_UNIVERSE, kind, 0, 0, 0, 0}
	msg := make([]byte, unix.SizeofNlMsghdr, unix.SizeofNlMsghdr+len(rt)+len(attr))
	msg = append(append(msg, rt...), attr...)
	binary.NativeEndian.PutUint32(msg[0:], uint32(len(msg)))
	binary.NativeEndian.PutUint16(msg[4:], unix.RTM_NEWROUTE)
	binary.NativeEndian.PutUint16(msg[6:], unix.NLM_F_REQUEST|unix.NLM_F_ACK|unix.NLM_F_CREATE|unix.NLM_F_REPLACE)
	binary.NativeEndian.PutUint32(msg[8:], 1)
	if err := unix.Sendto(fd, msg, 0, &unix.SockaddrNetlink{Family: unix.AF_NETLINK}); err != nil {
		return err
	}
	buf := make([]byte, 4096)
	n, _, err := unix.Recvfrom(fd, buf, 0)
	if err != nil {
		return err
	}
	if n < unix.SizeofNlMsghdr+4 || binary.NativeEndian.Uint16(buf[4:]) != unix.NLMSG_ERROR {
		return errors.New("unexpected netlink answer")
	}
	if code := int32(binary.NativeEndian.Uint32(buf[unix.SizeofNlMsghdr:])); code != 0 {
		return unix.Errno(-code)
	}
	return nil
}
