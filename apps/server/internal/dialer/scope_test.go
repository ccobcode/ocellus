package dialer

import (
	"net/netip"
	"testing"
)

// 只在某一台主机上有意义的地址与主机名: 回环, 未指定, 链路本地, 组播, 云元数据与 localhost 一类; 公网与私网地址不是.
func TestHostScopedNamesTheAddressesOfOneHost(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "127.8.9.10": true, "::1": true, "0.0.0.0": true, "::": true,
		"169.254.169.254": true, "fe80::1": true, "224.0.0.1": true, "100.100.100.200": true, "fd00:ec2::254": true,
		"::ffff:127.0.0.1": true,
		"8.8.8.8":          false, "10.0.0.5": false, "192.168.1.1": false, "100.64.0.1": false, "2001:db8::1": false,
	} {
		if got := HostScoped(netip.MustParseAddr(addr)) != ""; got != want {
			t.Errorf("HostScoped(%s) = %v, want %v", addr, got, want)
		}
	}
	for name, want := range map[string]bool{
		"localhost": true, "LOCALHOST.": true, "api.localhost": true, "host.docker.internal": true, "metadata.google.internal": true,
		"example.com": false, "localhost.example.com": false,
	} {
		if got := HostScopedName(name); got != want {
			t.Errorf("HostScopedName(%q) = %v, want %v", name, got, want)
		}
	}
	for addr, want := range map[string]bool{
		"127.0.0.1": true, "[::1]": true, " 169.254.169.254 ": true, "unix:///var/run/mysqld.sock": true, "localhost": true,
		"metadata.google.internal": true, "8.8.8.8": false, "10.0.0.5": false, "db.example.com": false, "": false,
	} {
		if got := HostScopedAddress(addr); got != want {
			t.Errorf("HostScopedAddress(%q) = %v, want %v", addr, got, want)
		}
	}
}
