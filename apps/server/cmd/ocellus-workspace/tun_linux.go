package main

import (
	"fmt"
	"net"
	"os"

	"golang.org/x/sys/unix"
)

const tunName = "tun0"

// tunSetup 建立 TUN 网卡，配上地址与默认路由，并交给容器内的 bridge-relay（uid 0）打开。
// 与 block 一样由宿主在共享容器网络命名空间且仅具 CAP_NET_ADMIN 的一次性辅助容器内运行；网卡已建好时不做改动。
func tunSetup() error {
	if _, err := net.InterfaceByName(tunName); err == nil {
		return nil
	}
	f, err := openTun()
	if err != nil {
		return err
	}
	defer f.Close()
	fd := int(f.Fd())
	if err := unix.IoctlSetInt(fd, unix.TUNSETOWNER, 0); err != nil {
		return fmt.Errorf("set the owner of %s: %w", tunName, err)
	}
	sock, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(sock)
	ifr, err := unix.NewIfreq(tunName)
	if err != nil {
		return err
	}
	if err := ifr.SetInet4Addr(net.IPv4(198, 18, 0, 1).To4()); err != nil {
		return err
	}
	if err := unix.IoctlIfreq(sock, unix.SIOCSIFADDR, ifr); err != nil {
		return fmt.Errorf("set the address of %s: %w", tunName, err)
	}
	ifr.SetUint16(unix.IFF_UP)
	if err := unix.IoctlIfreq(sock, unix.SIOCSIFFLAGS, ifr); err != nil {
		return fmt.Errorf("bring up %s: %w", tunName, err)
	}
	link, err := net.InterfaceByName(tunName)
	if err != nil {
		return err
	}
	if err := setRoute(&net.IPNet{IP: net.IPv4zero, Mask: net.CIDRMask(0, 32)}, unix.RTN_UNICAST, link.Index); err != nil {
		return fmt.Errorf("route through %s: %w", tunName, err)
	}
	// 最后才设为持久：中途失败时网卡随描述符关闭而消失，下次重建。
	if err := unix.IoctlSetInt(fd, unix.TUNSETPERSIST, 1); err != nil {
		return fmt.Errorf("keep %s: %w", tunName, err)
	}
	return nil
}

// attachTun 打开宿主已建好的 TUN 网卡；容器未启用 TUN 时返回 nil。
func attachTun() (*os.File, error) {
	if _, err := net.InterfaceByName(tunName); err != nil {
		return nil, nil
	}
	return openTun()
}

func openTun() (*os.File, error) {
	fd, err := unix.Open("/dev/net/tun", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, fmt.Errorf("open /dev/net/tun: %w", err)
	}
	ifr, err := unix.NewIfreq(tunName)
	if err != nil {
		_ = unix.Close(fd)
		return nil, err
	}
	ifr.SetUint16(unix.IFF_TUN | unix.IFF_NO_PI)
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, ifr); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("attach %s: %w", tunName, err)
	}
	return os.NewFile(uintptr(fd), tunName), nil
}
