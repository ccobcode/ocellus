package asset

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/ccobcode/ocellus/internal/journal"
)

func (f *fixture) resolve(t *testing.T, q NetworkQuery) (int64, error) {
	t.Helper()
	var id int64
	err := f.w.InTx(context.Background(), func(tx *journal.Tx) error {
		var err error
		id, err = f.svc.ResolveNetworkTx(context.Background(), tx, admin, q)
		return err
	})
	return id, err
}

func (f *fixture) mustResolve(t *testing.T, q NetworkQuery) int64 {
	t.Helper()
	id, err := f.resolve(t, q)
	if err != nil {
		t.Fatalf("resolve %+v: %v", q, err)
	}
	return id
}

func randPrivateIP() string {
	return fmt.Sprintf("10.%d.%d.%d", rand.IntN(256), rand.IntN(256), 1+rand.IntN(254))
}

// TestResolveNetworkFollowsAddressAndHost: 每条推导规则各给一例: 服务商接口与公网地址是公网, 绑定的主机给出它的平面,
// 只在一台主机上有意义的地址仅在绑定 HostID 时落到那台主机的局部平面 (按需建立), 私网地址仅按组织私网里的唯一同址主机定位, 其余为 0.
func TestResolveNetworkFollowsAddressAndHost(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.org(t, "Resolve")
	lan, other := f.network(t, a, "lan"), f.network(t, a, "lan")

	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Public: true, Address: "10.0.0.1"}); got != PublicNetworkID {
		t.Fatalf("provider API = %d, want public", got)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Address: "203.0.113.9"}); got != PublicNetworkID {
		t.Fatalf("public IP = %d, want public", got)
	}

	ip := randPrivateIP()
	bound := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{NetworkID: lan.ID, Key: ip}}).Host
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: bound.ID, Address: "db.internal"}); got != lan.ID {
		t.Fatalf("bound host = %d, want its plane %d", got, lan.ID)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Address: ip}); got != lan.ID {
		t.Fatalf("private IP with one same-address host = %d, want %d", got, lan.ID)
	}
	f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{NetworkID: other.ID, Key: ip}})
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Address: ip}); got != 0 {
		t.Fatalf("private IP on two planes = %d, want 0 (undecidable)", got)
	}

	pub := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: randIP()}}).Host
	local := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: pub.ID, Address: "127.0.0.1"})
	if n, err := f.svc.LocalNetworkOfHost(ctx, pub.ID); err != nil || n == nil || n.ID != local {
		t.Fatalf("loopback of a bound host = %d, local plane = %+v, %v", local, n, err)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: pub.ID, Address: "unix:///run/redis.sock"}); got != local {
		t.Fatalf("socket on a bound host = %d, want its local plane %d", got, local)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Address: "localhost"}); got != 0 {
		t.Fatalf("loopback with no host = %d, want 0", got)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, Address: "10.250.3.4"}); got != 0 {
		t.Fatalf("unknown private IP with no matching host = %d, want 0", got)
	}
}

// TestResolveNetworkChecksGivenAndKeepsCurrent: 明确给出的平面须是组织能用的, 绑定了主机时须是主机的平面或它的局部平面; 眼下的平面
// 还配得上时留着, 配不上时重新推导.
func TestResolveNetworkChecksGivenAndKeepsCurrent(t *testing.T) {
	f := newFixture(t)
	a, b := f.org(t, "GivenA"), f.org(t, "GivenB")
	lan, theirs := f.network(t, a, "lan"), f.network(t, b, "lan")
	h := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{NetworkID: lan.ID, Key: randPrivateIP()}}).Host

	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, NetworkID: lan.ID, Address: "10.1.2.3"}); got != lan.ID {
		t.Fatalf("given own plane = %d", got)
	}
	if _, err := f.resolve(t, NetworkQuery{OrganizationID: a, NetworkID: theirs.ID}); refusedKey(err) != "network.notUsable" {
		t.Fatalf("given foreign plane = %v, want network.notUsable", err)
	}
	if _, err := f.resolve(t, NetworkQuery{OrganizationID: a, HostID: h.ID, NetworkID: PublicNetworkID}); refusedKey(err) != "network.hostMismatch" {
		t.Fatalf("given plane that is not the host's = %v, want network.hostMismatch", err)
	}
	local := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: h.ID, Address: "127.0.0.1"})
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: h.ID, NetworkID: local}); got != local {
		t.Fatalf("given the host's local plane = %d, want %d", got, local)
	}

	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: h.ID, Address: "db.internal", Current: local}); got != local {
		t.Fatalf("current plane that still fits = %d, want it kept (%d)", got, local)
	}
	if got := f.mustResolve(t, NetworkQuery{OrganizationID: a, HostID: h.ID, Address: "db.internal", Current: PublicNetworkID}); got != lan.ID {
		t.Fatalf("current plane that no longer fits = %d, want re-derived %d", got, lan.ID)
	}
}

// TestHostPlanesListsTheHostsPlaneItsAttachedPlanesAndItsLocalPlane: 主机站在的平面是它所在的平面, 接入的平面与它的局部平面 (去重,
// 升序); 不存在的主机不在结果里. 网桥据此推链尾立足点能到哪些平面.
func TestHostPlanesListsTheHostsPlaneItsAttachedPlanesAndItsLocalPlane(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.org(t, "Planes")
	lan := f.network(t, a, "lan")
	h := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: randIP()}}).Host
	bare := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: randIP()}}).Host

	got, err := f.svc.HostPlanes(ctx, []int64{h.ID, bare.ID, 1 << 50})
	if err != nil || fmt.Sprint(got[h.ID]) != "[1]" || fmt.Sprint(got[bare.ID]) != "[1]" || len(got) != 2 {
		t.Fatalf("a host on the public plane only = %v, %v", got, err)
	}
	if err := f.svc.AttachHostNetwork(ctx, admin, a, h.ID, lan.ID, "192.168.7.5"); err != nil {
		t.Fatal(err)
	}
	local, err := f.svc.EnsureLocalPlane(ctx, admin, a, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, err = f.svc.HostPlanes(ctx, []int64{h.ID, bare.ID})
	if err != nil || fmt.Sprint(got[h.ID]) != fmt.Sprint([]int64{1, lan.ID, local.ID}) || fmt.Sprint(got[bare.ID]) != "[1]" {
		t.Fatalf("planes of an attached host = %v (lan %d, local %d), want [1 %d %d] and the bare host unchanged: %v", got[h.ID], lan.ID, local.ID, lan.ID, local.ID, err)
	}
	if none, err := f.svc.HostPlanes(ctx, nil); err != nil || len(none) != 0 {
		t.Fatalf("no hosts = %v, %v", none, err)
	}
}
