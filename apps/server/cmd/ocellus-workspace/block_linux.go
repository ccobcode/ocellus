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

// block 为参数地址, 默认网关及 Docker 宿主域名添加不可达路由以隔离宿主机.
// 需以特权 exec (CAP_NET_ADMIN) 运行, 容器内普通进程无法撤销.
func block(args []string) error {
	var dsts []*net.IPNet
	for _, a := range args {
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
	if gw, err := defaultGateway(); err == nil && gw != nil {
		dsts = append(dsts, hostNet(gw))
	}
	for _, name := range []string{"host.docker.internal", "gateway.docker.internal"} {
		if ips, err := net.LookupIP(name); err == nil {
			for _, ip := range ips {
				dsts = append(dsts, hostNet(ip))
			}
		}
	}
	for _, dst := range dsts {
		if dst.IP.IsLoopback() || dst.IP.IsUnspecified() {
			continue
		}
		if err := unreachable(dst); err != nil {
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

// defaultGateway 从 /proc/net/route 读取 IPv4 默认网关 (小端十六进制).
func defaultGateway() (net.IP, error) {
	f, err := os.Open("/proc/net/route")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 3 || fields[1] != "00000000" {
			continue
		}
		b, err := hex.DecodeString(fields[2])
		if err != nil || len(b) != 4 {
			continue
		}
		return net.IPv4(b[3], b[2], b[1], b[0]), nil
	}
	return nil, errors.New("no default route")
}

// unreachable 经 netlink 替换或添加不可达路由 (等效 ip route replace unreachable).
func unreachable(to *net.IPNet) error {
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
	rt := []byte{byte(family), byte(ones), 0, 0, unix.RT_TABLE_MAIN, unix.RTPROT_STATIC, unix.RT_SCOPE_UNIVERSE, unix.RTN_UNREACHABLE, 0, 0, 0, 0}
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
