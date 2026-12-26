package asset

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/internal/rule"
)

var admin = journal.User("admin")

type fakeMerge struct{ maps []MergeMap }

func (f *fakeMerge) RebindTx(_ context.Context, _ *journal.Tx, m MergeMap, _ journal.Actor) error {
	f.maps = append(f.maps, m)
	return nil
}

type fakeLeaving struct {
	calls [][]int64
	err   error
}

func (f *fakeLeaving) HostsLeavingTx(_ context.Context, _ *journal.Tx, _ int64, ids []int64, _ journal.Actor) error {
	f.calls = append(f.calls, slices.Clone(ids))
	return f.err
}

type fakeAssetDeletion struct{ calls [][]int64 }

func (f *fakeAssetDeletion) AssetsDeletedTx(_ context.Context, _ *journal.Tx, ids []int64, _ journal.Actor) error {
	f.calls = append(f.calls, ids)
	return nil
}

type fakeNetworkDeletion struct {
	calls []int64
	err   error
}

func (f *fakeNetworkDeletion) NetworkDeletingTx(_ context.Context, _ *journal.Tx, id int64, _ journal.Actor) error {
	f.calls = append(f.calls, id)
	return f.err
}

type fakeForms struct {
	mu       sync.Mutex
	next     int64
	startErr error
	items    map[int64][]json.RawMessage
	stopped  []int64
	archived []int64
}

func (f *fakeForms) StartForm(_ context.Context, workspaceID int64, role, _ string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.startErr != nil {
		return 0, f.startErr
	}
	if workspaceID != organization.AuthorWorkspaceID || role != FingerprintAuthorRole {
		return 0, fmt.Errorf("unexpected form %d %s", workspaceID, role)
	}
	f.next++
	return 1<<40 + f.next, nil
}

func (f *fakeForms) StopSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}

func (f *fakeForms) ArchiveSession(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.archived = append(f.archived, id)
	return nil
}

func (f *fakeForms) FormSnapshot(_ context.Context, id int64) ([]json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.items[id], nil
}

type fixture struct {
	svc      *Service
	w        *journal.Writer
	db       *sql.DB
	orgs     *organization.Service
	merge    *fakeMerge
	leaving  *fakeLeaving
	assetDel *fakeAssetDeletion
	netDel   *fakeNetworkDeletion
	forms    *fakeForms
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := openTestDB(t)
	w := journal.NewWriter(db, nil, nil)
	f := &fixture{w: w, db: db, merge: &fakeMerge{}, leaving: &fakeLeaving{}, assetDel: &fakeAssetDeletion{}, netDel: &fakeNetworkDeletion{},
		forms: &fakeForms{items: map[int64][]json.RawMessage{}}}
	f.svc = NewService(db, w, Ports{
		Exclusions: fixtureOrgs{f}, Organizations: fixtureOrgs{f},
		Merge: []MergeParticipant{f.merge}, HostLeaving: []HostLeavingParticipant{f.leaving},
		AssetDeletion: []AssetDeletionParticipant{f.assetDel}, NetworkDeletion: []NetworkDeletionParticipant{f.netDel}, Forms: f.forms,
	})
	f.orgs = organization.NewService(db, w, []organization.DeletionParticipant{f.svc})
	return f
}

// recordHost 在一个事务里经 RecordHostTx 登记全局主机。
func (f *fixture) recordHost(ctx context.Context, by journal.Actor, in HostRegisterInput) (h Host, created bool, err error) {
	err = f.w.InTx(ctx, func(tx *journal.Tx) error {
		h, created, err = f.svc.RecordHostTx(ctx, tx, by, in)
		return err
	})
	return h, created, err
}

// fixtureOrgs 是组织的存在性与排除规则（组织的 Service 在资产的之后建出，调用时才读）。
type fixtureOrgs struct{ f *fixture }

func (o fixtureOrgs) Exists(ctx context.Context, id int64) (bool, error) {
	return o.f.orgs.Exists(ctx, id)
}

func (o fixtureOrgs) MatchExclusion(ctx context.Context, orgID int64, action, target string) (*rule.Exclusion, error) {
	return o.f.orgs.MatchExclusion(ctx, orgID, action, target)
}

func (o fixtureOrgs) MatchExclusionTx(ctx context.Context, tx *journal.Tx, orgID int64, action, target string) (*rule.Exclusion, error) {
	return o.f.orgs.MatchExclusionTx(ctx, tx, orgID, action, target)
}

// org 建一个测试独占的组织，测试结束时删除（它的平面变为无主）。
func (f *fixture) org(t *testing.T, prefix string) int64 {
	t.Helper()
	o, err := f.orgs.Create(context.Background(), admin, fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.orgs.Delete(context.Background(), admin, o.ID) })
	return o.ID
}

func (f *fixture) exclude(t *testing.T, org int64, pattern string) {
	t.Helper()
	if _, _, err := f.orgs.UpsertExclusion(context.Background(), admin, organization.ExclusionInput{OrganizationID: org, Pattern: pattern}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) entries(t *testing.T, kind journal.Kind, id int64) []journal.Committed {
	t.Helper()
	got, err := f.w.Entries(context.Background(), journal.Query{Kind: kind, EntityID: journal.ID(id)})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func ops(cs []journal.Committed) []string {
	out := []string{}
	for _, c := range cs {
		out = append(out, fmt.Sprintf("%d:%s", c.Entry.OrganizationID, c.Entry.Op))
	}
	return out
}

// network 建组织的一张私网。
func (f *fixture) network(t *testing.T, org int64, slug string) Network {
	t.Helper()
	n, _, err := f.svc.UpsertNetwork(context.Background(), admin, NetworkUpsertInput{OrganizationID: org, Slug: fmt.Sprintf("%s-%d", slug, time.Now().UnixNano())})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// randIP 是 100.64.0.0/10 里的一个随机地址（测试之间不撞）。
func randIP() string {
	return fmt.Sprintf("100.%d.%d.%d", 64+rand.IntN(64), rand.IntN(256), 1+rand.IntN(254))
}

func randDomain(prefix string) string { return fmt.Sprintf("%s-%d.example", prefix, rand.Int64()) }

func (f *fixture) admit(t *testing.T, in AdmitInput) AdmitResult {
	t.Helper()
	res, err := f.svc.Admit(context.Background(), admin, in)
	if err != nil {
		t.Fatalf("admit %+v: %v", in.Target, err)
	}
	if res.Refused != nil {
		t.Fatalf("admit %+v refused: %v", in.Target, res.Refused)
	}
	return res
}

func refusedKey(err error) string {
	var r interface {
		ErrorKey() (string, map[string]any)
	}
	if errors.As(err, &r) {
		key, _ := r.ErrorKey()
		return key
	}
	return ""
}

// TestAdmitRefusesExcludedTargetOnEveryOrigin：命中排除规则时每条入组织路径都被拒，没有主机，没有条目，没有流水。
func TestAdmitRefusesExcludedTargetOnEveryOrigin(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitExcluded")
	source := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("src")}, Origin: journal.OriginRegister}).Host
	for _, origin := range []string{journal.OriginRegister, journal.OriginSurvey, journal.OriginResolve, journal.OriginDerive, journal.OriginFindingRef, journal.OriginResourceRef,
		journal.OriginAsset, journal.OriginProbeAnchor, journal.OriginProbeDiscovered} {
		ip := randIP()
		f.exclude(t, org, ip)
		in := AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}, Origin: origin}
		if origin == journal.OriginResolve || origin == journal.OriginDerive || origin == journal.OriginProbeDiscovered {
			in.SourceHostID = source.ID
		}
		res, err := f.svc.Admit(ctx, admin, in)
		if err != nil || res.Excluded == nil || refusedKey(res.Refused) != "exclusion.matched" || res.Joined {
			t.Fatalf("%s: admit = %+v, %v; want refused exclusion.matched", origin, res, err)
		}
		if _, err := f.svc.HostByKey(ctx, ip); err == nil {
			t.Fatalf("%s: the excluded host was created", origin)
		}
	}
	if got, _ := f.w.Entries(ctx, journal.Query{OrganizationID: org, Kind: journal.KindHost}); len(got) != 1 {
		t.Fatalf("journal = %v, want only the source host's joined entry", ops(got))
	}
}

// TestAdmitRefusesForeignAndOwnerlessPlanes：别的组织的平面，无主平面，非成员宿主机的局部平面不可入；成员宿主机的局部平面可入。
func TestAdmitRefusesForeignAndOwnerlessPlanes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "AdmitPlaneA"), f.org(t, "AdmitPlaneB")
	netB := f.network(t, b, "b-lan")
	res, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: a, Target: HostRef{NetworkID: netB.ID, Key: "10.1.2.3"}})
	if err != nil || refusedKey(res.Refused) != "network.foreign" {
		t.Fatalf("foreign plane = %+v, %v", res, err)
	}
	var ownerless int64
	if err := f.db.QueryRowContext(ctx, `INSERT INTO networks (key, kind, name) VALUES ($1, 'private', 'x') RETURNING id`, fmt.Sprintf("private:orphan-%d", time.Now().UnixNano())).Scan(&ownerless); err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: a, Target: HostRef{NetworkID: ownerless, Key: "10.1.2.3"}}); err != nil || refusedKey(res.Refused) != "network.ownerless" {
		t.Fatalf("ownerless plane = %+v, %v", res, err)
	}
	hostB := f.admit(t, AdmitInput{OrganizationID: b, Target: HostRef{Key: randIP()}}).Host
	local, err := f.svc.EnsureLocalPlane(ctx, admin, b, hostB.ID)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: a, Target: HostRef{Key: local.Key + "/127.0.0.1"}}); err != nil || refusedKey(res.Refused) != "network.hostNotMember" {
		t.Fatalf("local plane of a non-member host = %+v, %v", res, err)
	}
	// 同一个谓词回答 "组织能用哪些平面"（测绘选路，网桥的引用校验与就绪）：全局只有公网。
	planes := []int64{1, netB.ID, ownerless, local.ID}
	usable := func(org int64) map[int64]bool {
		t.Helper()
		got, err := f.svc.UsableNetworks(ctx, org, planes)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := usable(a); len(got) != 1 || !got[1] {
		t.Fatalf("planes organization A can use = %v, want the public plane only", got)
	}
	if got := usable(b); len(got) != 3 || !got[1] || !got[netB.ID] || !got[local.ID] {
		t.Fatalf("planes organization B can use = %v, want public, its plane and its member host's local plane", got)
	}
	if got := usable(0); len(got) != 1 || !got[1] {
		t.Fatalf("planes the global scope can use = %v, want the public plane only", got)
	}
	f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{ID: hostB.ID}})
	if res := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: local.Key + "/127.0.0.1"}, SourceHostID: hostB.ID}); !res.Joined {
		t.Fatalf("local plane of a member host = %+v", res)
	}
	if got := usable(a); len(got) != 2 || !got[local.ID] {
		t.Fatalf("planes organization A can use once the host is a member = %v, want public and the host's local plane", got)
	}
	if _, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: a, Target: HostRef{Key: "127.0.0.1"}}); err == nil {
		t.Fatal("a host-scoped address was admitted on the public plane")
	}
}

// TestAdmitUpgradesDerivedAndNeverDowngrades: derived 成员被显式登记时升级（host.sourced upgraded），registered 成员再收到 derived
// 只补来历；重复的同一条目是空操作。
func TestAdmitUpgradesDerivedAndNeverDowngrades(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitUpgrade")
	domain := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("d")}}).Host
	ip := randIP()
	if res := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}, SourceHostID: domain.ID, Origin: journal.OriginResolve}); !res.Joined {
		t.Fatalf("derived admit = %+v", res)
	}
	res := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}, Origin: journal.OriginRegister})
	if res.Joined || !res.Sourced || !res.Upgraded {
		t.Fatalf("explicit register of a derived member = %+v, want sourced and upgraded", res)
	}
	other := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("e")}}).Host
	if res := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}, SourceHostID: other.ID}); !res.Sourced || res.Upgraded {
		t.Fatalf("a new derived source on a registered member = %+v", res)
	}
	if res := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}}); res.Joined || res.Sourced {
		t.Fatalf("repeat = %+v, want a no-op", res)
	}
	all := f.entries(t, journal.KindHost, res.Host.ID)
	var orgOps []string
	for _, c := range all {
		if c.Entry.OrganizationID == org {
			orgOps = append(orgOps, string(c.Entry.Op))
		}
	}
	if fmt.Sprint(orgOps) != "[joined sourced sourced]" || all[0].Entry.Op != journal.OpCreated || all[0].Entry.OrganizationID != 0 {
		t.Fatalf("journal = %v", ops(all))
	}
	rows, err := f.svc.ListHosts(ctx, HostFilter{OrganizationID: org, Query: ip})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].Membership.Source != SourceRegistered || len(rows.Items[0].Membership.Sources) != 2 {
		t.Fatalf("membership = %+v, %v", rows.Items, err)
	}
}

// TestAdmitConcurrentRegistrationsJoinOnce：会话与节点回报并发登记同一台新主机：恰一条 host.joined，主机只建一次。
func TestAdmitConcurrentRegistrationsJoinOnce(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitRace")
	ip := randIP()
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Go(func() {
			_, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}})
			errs <- err
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	h, err := f.svc.HostByKey(ctx, ip)
	if err != nil {
		t.Fatal(err)
	}
	if got := ops(f.entries(t, journal.KindHost, h.ID)); fmt.Sprint(got) != fmt.Sprintf("[0:created %d:joined]", org) {
		t.Fatalf("journal = %v, want one created and one joined", got)
	}
}

// TestAdmitTxRollsBackWithCallerTransaction：调用方的事务失败时主机与条目一起回滚（漏洞没落库就不留成员关系）。
func TestAdmitTxRollsBackWithCallerTransaction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitRollback")
	ip := randIP()
	err := f.w.InTx(ctx, func(tx *journal.Tx) error {
		res, err := f.svc.AdmitTx(ctx, tx, admin, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip}, Origin: journal.OriginFindingRef})
		if err != nil || !res.Joined {
			t.Fatalf("admit in tx = %+v, %v", res, err)
		}
		return errors.New("finding insert failed")
	})
	if err == nil {
		t.Fatal("want the caller's error")
	}
	if _, err := f.svc.HostByKey(ctx, ip); err == nil {
		t.Fatal("the host survived the rolled-back transaction")
	}
	if res, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: 1 << 50, Target: HostRef{Key: ip}}); err == nil || res.Joined {
		t.Fatalf("admit into a missing organization = %+v, %v", res, err)
	}
}

// TestRemoveHostPrunesUnrootedEntriesAndCancelsSurveysAtomically：移出域名带走只派生自它的 IP，还有别的根的 IP 只少一条条目；
// 参与方失败时成员关系不删；成功时参与方收到全部离开的主机。
func TestRemoveHostPrunesUnrootedEntriesAndCancelsSurveysAtomically(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "RemoveHost")
	d := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("rm")}}).Host
	only := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, SourceHostID: d.ID}).Host
	both := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, SourceHostID: d.ID}).Host
	f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{ID: both.ID}})

	f.leaving.err = errors.New("survey cancel failed")
	if _, err := f.svc.RemoveHost(ctx, admin, org, d.Key); err == nil {
		t.Fatal("want the participant's error")
	}
	if ok, _ := f.svc.IsMember(ctx, org, d.ID); !ok {
		t.Fatal("membership deleted although the participant failed")
	}
	f.leaving.err = nil
	res, err := f.svc.RemoveHost(ctx, admin, org, d.Key)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Left) != 2 || len(res.Pruned) != 1 || res.Pruned[0].ID != both.ID {
		t.Fatalf("remove = %+v", res)
	}
	last := f.leaving.calls[len(f.leaving.calls)-1]
	if !slices.Contains(last, d.ID) || !slices.Contains(last, only.ID) || slices.Contains(last, both.ID) {
		t.Fatalf("participant got %v", last)
	}
	for id, want := range map[int64]string{d.ID: "removed", only.ID: "unrooted"} {
		got := f.entries(t, journal.KindHost, id)
		e := got[len(got)-1].Entry
		if e.Op != journal.OpLeft || e.Detail["via"] != want {
			t.Fatalf("host %d last entry = %+v, want left via %s", id, e, want)
		}
	}
	got := f.entries(t, journal.KindHost, both.ID)
	if e := got[len(got)-1].Entry; e.Op != journal.OpSourced || e.Detail["removed"] == nil {
		t.Fatalf("pruned host entry = %+v", e)
	}
	if ok, _ := f.svc.IsMember(ctx, org, both.ID); !ok {
		t.Fatal("the host with its own registered root left")
	}
	if _, err := f.svc.HostByKey(ctx, d.Key); err != nil {
		t.Fatal("removing a host deleted the fact")
	}
	if _, err := f.svc.RemoveHost(ctx, admin, org, d.Key); err == nil {
		t.Fatal("repeated remove succeeded")
	}
}

// TestNetworkCreateIsIdempotentForSameOwnerAndConflictsOtherwise：同一组织同键幂等返回，别的组织 409 keyTaken，无主 409 ownerless。
func TestNetworkCreateIsIdempotentForSameOwnerAndConflictsOtherwise(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "NetCreateA"), f.org(t, "NetCreateB")
	slug := fmt.Sprintf("hq-%d", time.Now().UnixNano())
	n, created, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: a, Slug: slug})
	if err != nil || !created {
		t.Fatalf("create = %+v, %v, %v", n, created, err)
	}
	again, created, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: a, Slug: slug})
	if err != nil || created || again.ID != n.ID {
		t.Fatalf("repeat = %+v, %v, %v", again, created, err)
	}
	var conflict ConflictError
	if _, _, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: b, Slug: slug}); !errors.As(err, &conflict) || conflict.Key != "network.keyTaken" {
		t.Fatalf("other owner = %v", err)
	}
	if got := ops(f.entries(t, journal.KindNetwork, n.ID)); fmt.Sprint(got) != fmt.Sprintf("[%d:created]", a) {
		t.Fatalf("journal = %v", got)
	}
	if err := f.orgs.Delete(ctx, admin, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: b, Slug: slug}); !errors.As(err, &conflict) || conflict.Key != "network.ownerless" {
		t.Fatalf("ownerless = %v", err)
	}
	if _, _, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: 1 << 50, Slug: slug + "-x"}); err == nil {
		t.Fatal("created a network for a missing organization")
	}
}

// TestOrganizationDeleteReleasesPlanesAndKeepsFacts：组织删除（asset 是参与方）释放平面、平面上的主机与资产原样，成员关系与路径
// 随组织删除；记（network、released）。之后把平面划给新组织：assigned，admit_hosts 逐台经闸门。
func TestOrganizationDeleteReleasesPlanesAndKeepsFacts(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a := f.org(t, "OrgDelA")
	n := f.network(t, a, "office")
	ip := "10.9.8.7"
	res, err := f.svc.UpsertAsset(ctx, admin, AssetWrite{OrganizationID: a, Observation: Observation{NetworkID: n.ID, IP: &ip, Port: 22}})
	if err != nil {
		t.Fatal(err)
	}
	orgA := a
	if _, _, err := f.svc.UpsertPath(ctx, admin, PathInput{OrganizationID: &orgA, URL: "https://shop.example/api"}); err != nil {
		t.Fatal(err)
	}
	if err := f.orgs.Delete(ctx, admin, a); err != nil {
		t.Fatal(err)
	}
	got, err := f.svc.GetNetwork(ctx, n.ID)
	if err != nil || got.OrganizationID != nil {
		t.Fatalf("network after delete = %+v, %v; want ownerless", got, err)
	}
	if _, err := f.svc.GetAsset(ctx, res.Asset.ID, 0); err != nil {
		t.Fatalf("asset gone: %v", err)
	}
	if ok, _ := f.svc.IsMember(ctx, a, res.Asset.HostID); ok {
		t.Fatal("membership survived")
	}
	if page, _ := f.svc.SearchPaths(ctx, PathFilter{OrganizationID: a}); page.Total != 0 {
		t.Fatal("paths survived")
	}
	nets := f.entries(t, journal.KindNetwork, n.ID)
	if e := nets[len(nets)-1].Entry; e.Op != journal.OpReleased || e.Detail["from_organization"] != float64(a) {
		t.Fatalf("network entries = %v", ops(nets))
	}
	orgs := f.entries(t, journal.KindOrganization, a)
	if e := orgs[len(orgs)-1].Entry; e.Op != journal.OpDeleted || e.Detail["counts"].(map[string]any)["ownerless_networks"] != float64(1) {
		t.Fatalf("organization deleted entry = %+v", e)
	}

	c, d := f.org(t, "OrgDelC"), f.org(t, "OrgDelD")
	f.exclude(t, c, "10.9.8.0/24")
	out, err := f.svc.AssignNetwork(ctx, admin, n.ID, c, true)
	if err != nil || !out.Assigned || out.Refused != 1 || out.Admitted != 0 {
		t.Fatalf("assign = %+v, %v; want assigned with the excluded host refused", out, err)
	}
	if again, err := f.svc.AssignNetwork(ctx, admin, n.ID, c, false); err != nil || again.Assigned {
		t.Fatalf("repeat assign = %+v, %v; want a no-op", again, err)
	}
	var conflict ConflictError
	if _, err := f.svc.AssignNetwork(ctx, admin, n.ID, d, false); !errors.As(err, &conflict) || conflict.Key != "network.owned" {
		t.Fatalf("assign an owned network = %v", err)
	}
	if _, err := f.svc.AssignNetwork(ctx, admin, PublicNetworkID, d, false); err == nil {
		t.Fatal("assigned the public network")
	}
	nets = f.entries(t, journal.KindNetwork, n.ID)
	if e := nets[len(nets)-1].Entry; e.Op != journal.OpAssigned || e.OrganizationID != c || e.Detail["via"] != "operator" {
		t.Fatalf("network entries = %v", ops(nets))
	}
}

// TestNetworkAssignConcurrentOwnersOneWins：两个组织并发划归同一无主平面，一个成功，另一个 409。
func TestNetworkAssignConcurrentOwnersOneWins(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	var id int64
	if err := f.db.QueryRowContext(ctx, `INSERT INTO networks (key, kind, name) VALUES ($1, 'private', 'x') RETURNING id`, fmt.Sprintf("private:race-%d", time.Now().UnixNano())).Scan(&id); err != nil {
		t.Fatal(err)
	}
	a, b := f.org(t, "AssignRaceA"), f.org(t, "AssignRaceB")
	var wg sync.WaitGroup
	results := make([]error, 2)
	for i, org := range []int64{a, b} {
		wg.Go(func() { _, results[i] = f.svc.AssignNetwork(ctx, admin, id, org, false) })
	}
	wg.Wait()
	if (results[0] == nil) == (results[1] == nil) {
		t.Fatalf("results = %v, want exactly one success", results)
	}
}

// TestEnsureLocalPlaneRequiresMemberAndHasNoOwner：局部平面随宿主机走，没有组织主人；调用的组织须是宿主机的成员；幂等。
func TestEnsureLocalPlaneRequiresMemberAndHasNoOwner(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "LocalA"), f.org(t, "LocalB")
	h := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: randIP()}}).Host
	if _, err := f.svc.EnsureLocalPlane(ctx, admin, b, h.ID); err == nil {
		t.Fatal("a non-member organization materialized the local plane")
	}
	n, err := f.svc.EnsureLocalPlane(ctx, admin, a, h.ID)
	if err != nil || n.OrganizationID != nil || n.Kind != NetworkKindLocal || *n.OwnerHostID != h.ID {
		t.Fatalf("local plane = %+v, %v", n, err)
	}
	f.admit(t, AdmitInput{OrganizationID: b, Target: HostRef{ID: h.ID}})
	again, err := f.svc.EnsureLocalPlane(ctx, admin, b, h.ID)
	if err != nil || again.ID != n.ID {
		t.Fatalf("second member = %+v, %v; want the same plane", again, err)
	}
	if got := ops(f.entries(t, journal.KindNetwork, n.ID)); fmt.Sprint(got) != "[0:created]" {
		t.Fatalf("journal = %v", got)
	}
}

// TestEnsurePrivatePlaneRefusesOwnerlessAndForeign：新建归调用的组织，已属本组织时只补空网段，别的组织或无主时拒绝，网段不合法只告警。
func TestEnsurePrivatePlaneRefusesOwnerlessAndForeign(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "PrivA"), f.org(t, "PrivB")
	key := fmt.Sprintf("vpc:test-%d", time.Now().UnixNano())
	res, err := f.svc.EnsurePrivatePlane(ctx, admin, a, key, "", "not-a-cidr")
	if err != nil || !res.Created || res.Warning == "" || networkOrg(res.Network) != a {
		t.Fatalf("create = %+v, %v", res, err)
	}
	res, err = f.svc.EnsurePrivatePlane(ctx, admin, a, key, "VPC", "10.0.0.0/16")
	if err != nil || res.Created || res.Network.CIDR != "10.0.0.0/16" || res.Network.Name != "VPC" {
		t.Fatalf("fill = %+v, %v", res, err)
	}
	if res, err := f.svc.EnsurePrivatePlane(ctx, admin, a, key, "VPC", "10.0.0.0/16"); err != nil || res.Created {
		t.Fatalf("repeat = %+v, %v", res, err)
	}
	if got := ops(f.entries(t, journal.KindNetwork, res.Network.ID)); fmt.Sprint(got) != fmt.Sprintf("[%d:created %d:updated]", a, a) {
		t.Fatalf("journal = %v", got)
	}
	if _, err := f.svc.EnsurePrivatePlane(ctx, admin, b, key, "", ""); refusedKey(err) != "network.foreign" {
		t.Fatalf("foreign = %v", err)
	}
	if err := f.orgs.Delete(ctx, admin, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.EnsurePrivatePlane(ctx, admin, b, key, "", ""); refusedKey(err) != "network.ownerless" {
		t.Fatalf("ownerless = %v", err)
	}
}

// TestAttachHostNetworkRequiresMemberHostAndAdmissiblePlane：主机须是成员，平面须可入；新接入与平面内 IP 变化各记一条，重复不记。
func TestAttachHostNetworkRequiresMemberHostAndAdmissiblePlane(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "AttachA"), f.org(t, "AttachB")
	h := f.admit(t, AdmitInput{OrganizationID: a, Target: HostRef{Key: randIP()}}).Host
	mine, theirs := f.network(t, a, "lan"), f.network(t, b, "lan")
	if err := f.svc.AttachHostNetwork(ctx, admin, b, h.ID, theirs.ID, ""); err == nil {
		t.Fatal("attached a host that is not a member")
	}
	if err := f.svc.AttachHostNetwork(ctx, admin, a, h.ID, theirs.ID, ""); refusedKey(err) != "network.foreign" {
		t.Fatalf("foreign plane = %v", err)
	}
	for _, ip := range []string{"192.168.1.5", "192.168.1.5", "192.168.1.6"} {
		if err := f.svc.AttachHostNetwork(ctx, admin, a, h.ID, mine.ID, ip); err != nil {
			t.Fatal(err)
		}
	}
	var updates int
	for _, c := range f.entries(t, journal.KindHost, h.ID) {
		if c.Entry.Op == journal.OpUpdated && c.Entry.Detail["network"] != nil {
			updates++
		}
	}
	if updates != 2 {
		t.Fatalf("network updates = %d, want 2 (the repeat is a no-op)", updates)
	}
}

// TestUpsertAssetMergesAndSkipsJournalWhenOnlySeenTimesChange：合并写入保留没给的字段；只刷新看到的时间不记流水；字段变了记
// （asset、updated）{fields}。
func TestUpsertAssetMergesAndSkipsJournalWhenOnlySeenTimesChange(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ip := randIP()
	code := 200
	first, err := f.svc.RecordObservation(ctx, journal.Node(1), Observation{IP: &ip, Port: 443, Protocol: "https", Security: "tls", HTTPStatusCode: &code, HTTPTitle: "Login"})
	if err != nil || !first.Created {
		t.Fatalf("first = %+v, %v", first, err)
	}
	same, err := f.svc.RecordObservation(ctx, journal.Node(1), Observation{IP: &ip, Port: 443})
	if err != nil || same.Changed || same.Asset.Protocol != "https" || same.Asset.HTTPTitle != "Login" || same.Asset.Security != "tls" {
		t.Fatalf("seen-only = %+v, %v; want the fields kept and no change", same.Asset, err)
	}
	changed, err := f.svc.RecordObservation(ctx, journal.Node(1), Observation{IP: &ip, Port: 443, HTTPTitle: "Dashboard"})
	if err != nil || !changed.Changed {
		t.Fatalf("changed = %+v, %v", changed, err)
	}
	got := f.entries(t, journal.KindAsset, first.Asset.ID)
	if fmt.Sprint(ops(got)) != "[0:created 0:updated]" || fmt.Sprint(got[1].Entry.Detail["fields"]) != "[http_title]" || got[1].Entry.Actor.Kind != journal.ActorNode {
		t.Fatalf("journal = %+v", got)
	}
}

// TestUpsertAssetAdmitsBeforeWritingAndRefusesExcluded：组织的资产登记先让主机入组织（同一事务）；命中排除规则或平面不可入时整笔
// 拒绝，什么也不写。
func TestUpsertAssetAdmitsBeforeWritingAndRefusesExcluded(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "UpsertAdmit")
	ip := randIP()
	res, err := f.svc.UpsertAsset(ctx, journal.Session(7, 0, ""), AssetWrite{OrganizationID: org, Observation: Observation{IP: &ip, Port: 8080}})
	if err != nil || !res.Admit.Joined || !res.Created {
		t.Fatalf("upsert = %+v, %v", res, err)
	}
	if ok, _ := f.svc.IsMember(ctx, org, res.Asset.HostID); !ok {
		t.Fatal("the asset's host did not join")
	}
	bad := randIP()
	f.exclude(t, org, bad)
	if _, err := f.svc.UpsertAsset(ctx, admin, AssetWrite{OrganizationID: org, Observation: Observation{IP: &bad, Port: 80}}); refusedKey(err) != "exclusion.matched" {
		t.Fatalf("excluded = %v", err)
	}
	if _, err := f.svc.HostByKey(ctx, bad); err == nil {
		t.Fatal("the excluded host was written")
	}
	other := f.org(t, "UpsertAdmitOther")
	n := f.network(t, other, "dc")
	lan := "10.4.4.4"
	if _, err := f.svc.UpsertAsset(ctx, admin, AssetWrite{OrganizationID: org, Observation: Observation{NetworkID: n.ID, IP: &lan, Port: 80}}); refusedKey(err) != "network.foreign" {
		t.Fatalf("foreign plane = %v", err)
	}
}

// TestDeleteAssetRemovesIDFromFindingsAndIntakes：删资产在同一事务里交给参与方（漏洞、Expkit 录入）并从指纹录入里去掉编号。
func TestDeleteAssetRemovesIDFromFindingsAndIntakes(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ip := randIP()
	a, err := f.svc.RecordObservation(ctx, admin, Observation{IP: &ip, Port: 21})
	if err != nil {
		t.Fatal(err)
	}
	keep, err := f.svc.RecordObservation(ctx, admin, Observation{IP: &ip, Port: 25})
	if err != nil {
		t.Fatal(err)
	}
	intake, _, err := f.svc.UpsertFingerprintIntake(ctx, admin, UpsertFingerprintIntakeInput{Name: fmt.Sprintf("Svc %d", time.Now().UnixNano()), Rationale: "seen", SourceAssetIDs: []int64{a.Asset.ID, keep.Asset.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.DeleteAsset(ctx, admin, a.Asset.ID); err != nil {
		t.Fatal(err)
	}
	if len(f.assetDel.calls) != 1 || f.assetDel.calls[0][0] != a.Asset.ID {
		t.Fatalf("participant calls = %v", f.assetDel.calls)
	}
	got, err := f.svc.GetFingerprintIntake(ctx, intake.ID)
	if err != nil || fmt.Sprint(got.SourceAssetIDs) != fmt.Sprintf("[%d]", keep.Asset.ID) {
		t.Fatalf("intake asset ids = %v, %v", got.SourceAssetIDs, err)
	}
	if e := f.entries(t, journal.KindAsset, a.Asset.ID); fmt.Sprint(ops(e)) != "[0:created 0:deleted]" || e[1].Entry.Detail["label"] != ip+":21" {
		t.Fatalf("journal = %+v", e)
	}
	if err := f.svc.DeleteAsset(ctx, admin, a.Asset.ID); err == nil {
		t.Fatal("repeated delete succeeded")
	}
}

// TestMergeNetworksRebindsEveryReferrer：同址主机合并（同端口资产合并，较新的观测胜出，标签并集），其余主机搬家改键，两台都有局部
// 平面时递归合并，只有被并主机有时改键，成员条目并集，派生来源改指，录入的资产编号改写；参与方收到完整映射；被并掉的行都删了。
func TestMergeNetworksRebindsEveryReferrer(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "Merge")
	src, dst := f.network(t, org, "lan-src"), f.network(t, org, "vpc-dst")
	at := func(n Network, addr string) HostRef { return HostRef{NetworkID: n.ID, Key: addr} }

	// 同一台 10.0.0.5 从两个立足点各看见一次；两边各有 22 端口（冲突）与各自独有的端口。
	shared := "10.0.0.5"
	dstHost := f.admit(t, AdmitInput{OrganizationID: org, Target: at(dst, shared)}).Host
	srcHost := f.admit(t, AdmitInput{OrganizationID: org, Target: at(src, shared)}).Host
	obs := func(n Network, port int, title string, tech ...string) AssetWriteResult {
		ip := shared
		res, err := f.svc.RecordObservation(ctx, admin, Observation{NetworkID: n.ID, IP: &ip, Port: port, HTTPTitle: title, Technologies: tech})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	oldSSH := obs(dst, 22, "old", "OpenSSH")
	time.Sleep(10 * time.Millisecond)
	newSSH := obs(src, 22, "new", "Dropbear")
	onlySrc := obs(src, 3306, "")
	moved := f.admit(t, AdmitInput{OrganizationID: org, Target: at(src, "10.0.0.6"), SourceHostID: srcHost.ID}).Host

	// 两台被合并主机各有局部平面，局部平面里各有一台 127.0.0.1。
	srcLocal, err := f.svc.EnsureLocalPlane(ctx, admin, org, srcHost.ID)
	if err != nil {
		t.Fatal(err)
	}
	dstLocal, err := f.svc.EnsureLocalPlane(ctx, admin, org, dstHost.ID)
	if err != nil {
		t.Fatal(err)
	}
	srcLoop := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: srcLocal.Key + "/127.0.0.1"}, SourceHostID: srcHost.ID}).Host
	dstLoop := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: dstLocal.Key + "/127.0.0.1"}, SourceHostID: dstHost.ID}).Host

	intake, _, err := f.svc.UpsertFingerprintIntake(ctx, admin, UpsertFingerprintIntakeInput{Name: fmt.Sprintf("Merge %d", time.Now().UnixNano()), Rationale: "x",
		SourceAssetIDs: []int64{newSSH.Asset.ID, oldSSH.Asset.ID, onlySrc.Asset.ID}})
	if err != nil {
		t.Fatal(err)
	}

	res, err := f.svc.MergeNetworks(ctx, admin, src.ID, dst.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if res.HostsMerged != 2 || res.HostsMoved != 1 || res.AssetsMerged != 1 || res.LocalPlanesMerged != 1 {
		t.Fatalf("merge = %+v", res)
	}
	m := f.merge.maps[len(f.merge.maps)-1]
	if m.Hosts[srcHost.ID] != dstHost.ID || m.Hosts[srcLoop.ID] != dstLoop.ID || m.Networks[src.ID] != dst.ID || m.Networks[srcLocal.ID] != dstLocal.ID ||
		m.Assets[newSSH.Asset.ID] != oldSSH.Asset.ID || !slices.Contains(m.Rekeyed, moved.ID) {
		t.Fatalf("merge map = %+v", m)
	}
	ssh, err := f.svc.GetAsset(ctx, oldSSH.Asset.ID, 0)
	if err != nil || ssh.Asset.HTTPTitle != "new" || !slices.Contains(ssh.Asset.Technologies, "OpenSSH") || !slices.Contains(ssh.Asset.Technologies, "Dropbear") {
		t.Fatalf("merged asset = %+v, %v", ssh, err)
	}
	if a, err := f.svc.GetAsset(ctx, onlySrc.Asset.ID, 0); err != nil || a.Asset.HostID != dstHost.ID {
		t.Fatalf("moved asset = %+v, %v", a, err)
	}
	if h, err := f.svc.HostByID(ctx, moved.ID); err != nil || h.NetworkID != dst.ID || h.Key != dst.Key+"/10.0.0.6" || h.SourceHostID == nil || *h.SourceHostID != dstHost.ID {
		t.Fatalf("moved host = %+v, %v", h, err)
	}
	if ok, _ := f.svc.IsMember(ctx, org, moved.ID); !ok {
		t.Fatal("the moved host's derived membership was lost")
	}
	for _, id := range []int64{srcHost.ID, srcLoop.ID} {
		if _, err := f.svc.HostByID(ctx, id); err == nil {
			t.Fatalf("merged host %d still exists", id)
		}
	}
	for _, id := range []int64{src.ID, srcLocal.ID} {
		if _, err := f.svc.GetNetwork(ctx, id); err == nil {
			t.Fatalf("merged network %d still exists", id)
		}
	}
	got, _ := f.svc.GetFingerprintIntake(ctx, intake.ID)
	if fmt.Sprint(got.SourceAssetIDs) != fmt.Sprintf("[%d %d]", oldSSH.Asset.ID, onlySrc.Asset.ID) {
		t.Fatalf("intake asset ids = %v", got.SourceAssetIDs)
	}
	hostEntries := f.entries(t, journal.KindHost, srcHost.ID)
	if e := hostEntries[len(hostEntries)-1].Entry; e.Op != journal.OpMerged || e.Detail["into"] != float64(dstHost.ID) {
		t.Fatalf("merged host entry = %+v", e)
	}
	netEntries := f.entries(t, journal.KindNetwork, src.ID)
	if e := netEntries[len(netEntries)-1].Entry; e.Op != journal.OpMerged || e.OrganizationID != org || e.Detail["hosts_moved"] != float64(1) {
		t.Fatalf("merged network entry = %+v", e)
	}
	if _, err := f.svc.MergeNetworks(ctx, admin, src.ID, dst.ID, 0); err == nil {
		t.Fatal("repeated merge succeeded")
	}
}

// TestMergeNetworksRekeysLoneLocalPlaneAndChecksOwners：只有被并主机有局部平面时改键给留下的主机；主人不同（有主与无主）时拒绝，
// 两个无主平面可以归并。
func TestMergeNetworksRekeysLoneLocalPlaneAndChecksOwners(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "MergeLocal")
	src, dst := f.network(t, org, "a"), f.network(t, org, "b")
	from := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{NetworkID: src.ID, Key: "10.7.7.7"}}).Host
	to := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{NetworkID: dst.ID, Key: "10.7.7.7"}}).Host
	local, err := f.svc.EnsureLocalPlane(ctx, admin, org, from.ID)
	if err != nil {
		t.Fatal(err)
	}
	loop := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: local.Key + "/127.0.0.1"}, SourceHostID: from.ID}).Host
	if _, err := f.svc.MergeNetworks(ctx, admin, src.ID, dst.ID, 0); err != nil {
		t.Fatal(err)
	}
	n, err := f.svc.GetNetwork(ctx, local.ID)
	if err != nil || n.Key != localPlaneKey(to.ID) || *n.OwnerHostID != to.ID {
		t.Fatalf("rekeyed local plane = %+v, %v", n, err)
	}
	if h, err := f.svc.HostByID(ctx, loop.ID); err != nil || h.Key != localPlaneKey(to.ID)+"/127.0.0.1" {
		t.Fatalf("host in the rekeyed plane = %+v, %v", h, err)
	}
	if ok, _ := f.svc.IsMember(ctx, org, loop.ID); !ok {
		t.Fatal("the loopback host lost its membership (its source was merged)")
	}

	other := f.network(t, f.org(t, "MergeOther"), "c")
	if _, err := f.svc.MergeNetworks(ctx, admin, dst.ID, other.ID, 0); err == nil {
		t.Fatal("merged networks of two organizations")
	}
	var o1, o2 int64
	for _, id := range []*int64{&o1, &o2} {
		if err := f.db.QueryRowContext(ctx, `INSERT INTO networks (key, kind, name) VALUES ($1, 'private', 'x') RETURNING id`, fmt.Sprintf("private:legacy-%d", rand.Int64())).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.svc.MergeNetworks(ctx, admin, o1, o2, 0); err != nil {
		t.Fatalf("merge two ownerless networks = %v", err)
	}
	if _, err := f.svc.MergeNetworks(ctx, admin, o2, dst.ID, 0); err == nil {
		t.Fatal("merged an ownerless network into an owned one")
	}
	// 探针的自动归并带着它的组织：两个平面都须归这个组织，否则是闸门式的拒绝（什么也不写）。
	if _, err := f.svc.MergeNetworks(ctx, admin, o2, dst.ID, org); refusedKey(err) != "network.ownerless" {
		t.Fatalf("scoped merge of an ownerless network = %v, want refused network.ownerless", err)
	}
	if _, err := f.svc.MergeNetworks(ctx, admin, other.ID, dst.ID, org); refusedKey(err) != "network.foreign" {
		t.Fatalf("scoped merge of another organization's network = %v, want refused network.foreign", err)
	}
}

// TestDeleteNetworkReportsEachBlockerAndIsAtomic：有主机 409 hasHosts；参与方回答的阻挡让整笔回滚；空平面删除并记 detached_hosts。
func TestDeleteNetworkReportsEachBlockerAndIsAtomic(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "NetDelete")
	busy, empty := f.network(t, org, "busy"), f.network(t, org, "empty")
	h := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{NetworkID: busy.ID, Key: "10.3.3.3"}}).Host
	if err := f.svc.AttachHostNetwork(ctx, admin, org, h.ID, empty.ID, "10.4.0.1"); err != nil {
		t.Fatal(err)
	}
	var conflict ConflictError
	if err := f.svc.DeleteNetwork(ctx, admin, busy.ID); !errors.As(err, &conflict) || conflict.Key != "network.hasHosts" {
		t.Fatalf("busy = %v", err)
	}
	f.netDel.err = ConflictError{Msg: "still has nodes", Key: "network.hasNodes"}
	if err := f.svc.DeleteNetwork(ctx, admin, empty.ID); !errors.As(err, &conflict) || conflict.Key != "network.hasNodes" {
		t.Fatalf("blocked by a participant = %v", err)
	}
	if _, err := f.svc.GetNetwork(ctx, empty.ID); err != nil {
		t.Fatal("blocked delete removed the network")
	}
	f.netDel.err = nil
	if err := f.svc.DeleteNetwork(ctx, admin, empty.ID); err != nil {
		t.Fatal(err)
	}
	got := f.entries(t, journal.KindNetwork, empty.ID)
	if e := got[len(got)-1].Entry; e.Op != journal.OpDeleted || e.Detail["detached_hosts"] != float64(1) {
		t.Fatalf("journal = %+v", got)
	}
	if err := f.svc.DeleteNetwork(ctx, admin, PublicNetworkID); err == nil {
		t.Fatal("deleted the public network")
	}
}

// TestUpsertPathRequiresOrganizationAndIsIdempotent：路径必须属于组织；同一路径再次提交只在说明变了时记 updated。
func TestUpsertPathRequiresOrganizationAndIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, _, err := f.svc.UpsertPath(ctx, admin, PathInput{URL: "https://a.example/x"}); err == nil {
		t.Fatal("a path without an organization was written")
	}
	org := f.org(t, "Paths")
	in := PathInput{OrganizationID: &org, URL: "https://a.example/login?next=1", Method: "post"}
	p, created, err := f.svc.UpsertPath(ctx, journal.Session(3, 0, ""), in)
	if err != nil || !created || p.Path != "/login" || p.Method != "POST" {
		t.Fatalf("create = %+v, %v, %v", p, created, err)
	}
	if _, created, err := f.svc.UpsertPath(ctx, admin, in); err != nil || created {
		t.Fatalf("repeat = %v, %v", created, err)
	}
	in.Description = "login form"
	if _, _, err := f.svc.UpsertPath(ctx, admin, in); err != nil {
		t.Fatal(err)
	}
	got := f.entries(t, journal.KindPath, p.ID)
	if fmt.Sprint(ops(got)) != fmt.Sprintf("[%d:created %d:updated]", org, org) || got[0].Entry.Actor.Kind != journal.ActorSession {
		t.Fatalf("journal = %+v", got)
	}
}

// TestDeletePathIsHardAndJournaled：删除是硬删并留痕；会话读别的组织的路径 404。
func TestDeletePathIsHardAndJournaled(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org, other := f.org(t, "PathDel"), f.org(t, "PathDelOther")
	p, _, err := f.svc.UpsertPath(ctx, admin, PathInput{OrganizationID: &org, URL: "https://b.example/api"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetPath(ctx, p.ID, other); err == nil {
		t.Fatal("another organization read the path")
	}
	if err := f.svc.DeletePath(ctx, admin, p.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRowContext(ctx, `SELECT count(*) FROM paths WHERE id = $1`, p.ID).Scan(&n); err != nil || n != 0 {
		t.Fatalf("path rows = %d, %v; want a hard delete", n, err)
	}
	if got := f.entries(t, journal.KindPath, p.ID); got[len(got)-1].Entry.Op != journal.OpDeleted {
		t.Fatalf("journal = %v", ops(got))
	}
	if err := f.svc.DeletePath(ctx, admin, p.ID); err == nil {
		t.Fatal("repeated delete succeeded")
	}
}

// TestUpdateFingerprintRenameKeepsKeyAndRetagsAssets / 删除去标签：改名不改键，同一事务把资产标签里的旧名换成新名；删除去掉它。
func TestUpdateFingerprintRenameKeepsKeyAndRetagsAssets(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	n := time.Now().UnixNano()
	title := fmt.Sprintf("uniq-title-%d", n)
	fp, err := f.svc.CreateFingerprint(ctx, admin, Fingerprint{Name: fmt.Sprintf("Tag %d", n), Category: "app", RuleDSL: fmt.Sprintf(`http.body.title="%s"`, title), Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.svc.DeleteFingerprint(context.Background(), admin, fp.ID) })
	ip := randIP()
	a, err := f.svc.RecordObservation(ctx, admin, Observation{IP: &ip, Port: 80, HTTPBody: "<title>" + title + "</title>"})
	if err != nil || !slices.Contains(a.Asset.Technologies, fp.Name) {
		t.Fatalf("tagged asset = %+v, %v", a.Asset.Technologies, err)
	}
	newName := fmt.Sprintf("Renamed %d", n)
	got, err := f.svc.UpdateFingerprint(ctx, admin, fp.ID, FingerprintPatch{Name: &newName})
	if err != nil || got.Key != fp.Key || got.Name != newName || got.RuleDSL != fp.RuleDSL {
		t.Fatalf("rename = %+v, %v; want the key and DSL kept", got, err)
	}
	after, _ := f.svc.GetAsset(ctx, a.Asset.ID, 0)
	if slices.Contains(after.Asset.Technologies, fp.Name) || !slices.Contains(after.Asset.Technologies, newName) {
		t.Fatalf("tags after rename = %v", after.Asset.Technologies)
	}
	if _, err := f.svc.UpdateFingerprint(ctx, admin, fp.ID, FingerprintPatch{Name: &newName}); err != nil {
		t.Fatal(err)
	}
	entries := f.entries(t, journal.KindFingerprint, fp.ID)
	if fmt.Sprint(ops(entries)) != "[0:created 0:updated]" || entries[1].Entry.Detail["renamed_from"] != fp.Name || entries[1].Entry.Detail["retagged"] != float64(1) {
		t.Fatalf("journal = %+v", entries)
	}
	if err := f.svc.DeleteFingerprint(ctx, admin, fp.ID); err != nil {
		t.Fatal(err)
	}
	after, _ = f.svc.GetAsset(ctx, a.Asset.ID, 0)
	if slices.Contains(after.Asset.Technologies, newName) {
		t.Fatalf("tags after delete = %v", after.Asset.Technologies)
	}
	if e := f.entries(t, journal.KindFingerprint, fp.ID); e[len(e)-1].Entry.Op != journal.OpDeleted || e[len(e)-1].Entry.Detail["retagged"] != float64(1) {
		t.Fatalf("journal = %+v", e)
	}
}

func draftItem(t *testing.T, d FingerprintDraft) json.RawMessage {
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// TestApproveFingerprintIntakeKeepsAuthoringWhenFormStartFails：批准先提交（记批准者），编写会话起不来时录入停在 authoring 且没有
// 会话（503），重试开出会话且不重记批准。
func TestApproveFingerprintIntakeKeepsAuthoringWhenFormStartFails(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	intake, created, err := f.svc.UpsertFingerprintIntake(ctx, journal.Session(11, 0, ""), UpsertFingerprintIntakeInput{Name: fmt.Sprintf("Approve %d", time.Now().UnixNano()), Rationale: "seen twice"})
	if err != nil || !created || intake.SourceSessionID != 11 {
		t.Fatalf("create = %+v, %v, %v", intake, created, err)
	}
	// 规则编写工作空间里不能提交录入（与 Expkit 录入同一条规矩，由 Service 把关）
	if _, _, err := f.svc.UpsertFingerprintIntake(ctx, journal.Session(12, 0, ""), UpsertFingerprintIntakeInput{Name: "From The Lab", Rationale: "x",
		SourceOrganizationID: organization.AuthorWorkspaceID}); !errors.As(err, new(InvalidError)) || !strings.Contains(err.Error(), "rule authoring workspace") {
		t.Fatalf("intake from the author workspace = %v, want an invalid error naming the workspace", err)
	}
	if again, created, _ := f.svc.UpsertFingerprintIntake(ctx, journal.Session(11, 0, ""), UpsertFingerprintIntakeInput{Name: intake.Name, Rationale: "again"}); created || again.ID != intake.ID {
		t.Fatal("the same session's repeat created a second pending intake")
	}
	f.forms.startErr = errors.New("runtime busy")
	_, err = f.svc.ApproveFingerprintIntake(ctx, admin, intake.ID, "look at headers")
	if unavailable, ok := errors.AsType[UnavailableError](err); !ok || unavailable.Intake == nil || unavailable.Intake.Status != FingerprintIntakeStatusAuthoring {
		t.Fatalf("approve with a failing form = %v", err)
	}
	cur, _ := f.svc.GetFingerprintIntake(ctx, intake.ID)
	if cur.Status != FingerprintIntakeStatusAuthoring || cur.FormSessionID != 0 || f.actorOf(t, intake.ID, journal.OpApproved) != "admin" || cur.ReviewNote != "look at headers" {
		t.Fatalf("intake after the failed start = %+v", cur)
	}
	f.forms.startErr = nil
	got, err := f.svc.ApproveFingerprintIntake(ctx, journal.User("other"), intake.ID, "")
	if err != nil || got.FormSessionID == 0 || f.actorOf(t, intake.ID, journal.OpApproved) != "admin" {
		t.Fatalf("retry = %+v, %v; want a form and the first approver kept", got, err)
	}
	if fmt.Sprint(ops(f.entries(t, journal.KindFingerprintIntake, intake.ID))) != "[0:created 0:approved 0:updated]" {
		t.Fatalf("journal = %v", ops(f.entries(t, journal.KindFingerprintIntake, intake.ID)))
	}
}

// TestInstallFingerprintIntakeRequiresAuthoringAndSubmittedSnapshot: pending 与已结束的录入 409；摘要不在已交项里 409；成功时规则
// 与录入同一事务，装的是快照而记下终审者与摘要；驳回后关表单的反应步骤停下并归档会话。
func TestInstallFingerprintIntakeRequiresAuthoringAndSubmittedSnapshot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	n := time.Now().UnixNano()
	intake, _, err := f.svc.UpsertFingerprintIntake(ctx, admin, UpsertFingerprintIntakeInput{Name: fmt.Sprintf("Install %d", n), Rationale: "x"})
	if err != nil {
		t.Fatal(err)
	}
	draft := FingerprintDraft{Name: fmt.Sprintf("Installed %d", n), Category: "app", RuleDSL: fmt.Sprintf(`http.body.title="install-%d"`, n)}
	sum := FingerprintDraftSHA256(draft)
	var conflict ConflictError
	if _, err := f.svc.InstallFingerprintIntake(ctx, admin, intake.ID, FingerprintInstall{SHA256: sum}); !errors.As(err, &conflict) || conflict.Key != "intake.notApproved" {
		t.Fatalf("install pending = %v", err)
	}
	approved, err := f.svc.ApproveFingerprintIntake(ctx, admin, intake.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	// 不合法的草稿也是一项快照，带校验不过的原因（与 Expkit 录入同形）
	broken := FingerprintDraft{Name: fmt.Sprintf("Broken %d", n), Category: "app", RuleDSL: `http.body.title=`}
	f.forms.mu.Lock()
	f.forms.items[approved.FormSessionID] = []json.RawMessage{draftItem(t, broken)}
	f.forms.mu.Unlock()
	snap, err := f.svc.FingerprintIntakeSnapshot(ctx, intake.ID)
	if err != nil || snap.SHA256 != FingerprintDraftSHA256(broken) || len(snap.Items) != 1 || snap.Items[0].Error == "" || snap.Items[0].Validation != nil {
		t.Fatalf("snapshot of an invalid draft = %+v, %v; want one item with its error", snap, err)
	}
	f.forms.mu.Lock()
	f.forms.items[approved.FormSessionID] = []json.RawMessage{draftItem(t, draft)}
	f.forms.mu.Unlock()
	snap, err = f.svc.FingerprintIntakeSnapshot(ctx, intake.ID)
	if err != nil || snap.SHA256 != sum || len(snap.Items) != 1 || snap.Items[0].Validation == nil || !snap.Items[0].Validation.Valid {
		t.Fatalf("snapshot = %+v, %v", snap, err)
	}
	if _, err := f.svc.InstallFingerprintIntake(ctx, admin, intake.ID, FingerprintInstall{SHA256: "deadbeef"}); !errors.As(err, &conflict) || conflict.Key != "intake.snapshotChanged" {
		t.Fatalf("install an unseen snapshot = %v", err)
	}
	res, err := f.svc.InstallFingerprintIntake(ctx, journal.User("final"), intake.ID, FingerprintInstall{SHA256: sum, Note: "ship it"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.svc.DeleteFingerprint(context.Background(), admin, res.Fingerprint.ID) })
	if res.Fingerprint.RuleDSL != draft.RuleDSL || res.Intake.Status != FingerprintIntakeStatusInstalled || res.Intake.InstalledSHA256 != sum ||
		f.actorOf(t, intake.ID, journal.OpInstalled) != "final" || f.actorOf(t, intake.ID, journal.OpApproved) != "admin" ||
		res.Intake.InstalledFingerprintID != res.Fingerprint.ID || res.Intake.DecisionNote != "ship it" {
		t.Fatalf("install = %+v / %+v", res.Fingerprint, res.Intake)
	}
	if got := ops(f.entries(t, journal.KindFingerprint, res.Fingerprint.ID)); fmt.Sprint(got) != "[0:created]" {
		t.Fatalf("fingerprint journal = %v", got)
	}
	if got := ops(f.entries(t, journal.KindFingerprintIntake, intake.ID)); fmt.Sprint(got) != "[0:created 0:approved 0:updated 0:installed]" {
		t.Fatalf("intake journal = %v", got)
	}
	if _, err := f.svc.InstallFingerprintIntake(ctx, admin, intake.ID, FingerprintInstall{SHA256: sum}); !errors.As(err, &conflict) || conflict.Key != "intake.finalized" {
		t.Fatalf("repeated install = %v", err)
	}
	if err := f.svc.CloseFingerprintIntakeForm(ctx, intake.ID); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(f.forms.stopped, approved.FormSessionID) || !slices.Contains(f.forms.archived, approved.FormSessionID) {
		t.Fatalf("form not retired: stopped %v archived %v", f.forms.stopped, f.forms.archived)
	}
}

// TestRejectFingerprintIntakeArchivesFormByReaction：驳回记终审者（不覆盖批准者）；已结束的录入再驳回 409；关表单的反应步骤幂等。
func TestRejectFingerprintIntakeArchivesFormByReaction(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	intake, _, err := f.svc.UpsertFingerprintIntake(ctx, admin, UpsertFingerprintIntakeInput{Name: fmt.Sprintf("Reject %d", time.Now().UnixNano()), Rationale: "x"})
	if err != nil {
		t.Fatal(err)
	}
	approved, err := f.svc.ApproveFingerprintIntake(ctx, admin, intake.ID, "go")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.CloseFingerprintIntakeForm(ctx, intake.ID); err != nil || len(f.forms.stopped) != 0 {
		t.Fatalf("closing the form of an open intake = %v, stopped %v", err, f.forms.stopped)
	}
	got, err := f.svc.RejectFingerprintIntake(ctx, journal.User("boss"), intake.ID, "duplicate")
	if err != nil || got.Status != FingerprintIntakeStatusRejected || f.actorOf(t, intake.ID, journal.OpRejected) != "boss" ||
		f.actorOf(t, intake.ID, journal.OpApproved) != "admin" || got.ReviewNote != "go" || got.DecisionNote != "duplicate" {
		t.Fatalf("reject = %+v, %v", got, err)
	}
	e := f.entries(t, journal.KindFingerprintIntake, intake.ID)
	if last := e[len(e)-1].Entry; last.Op != journal.OpRejected || last.Detail["stage"] != FingerprintIntakeStatusAuthoring {
		t.Fatalf("journal = %+v", last)
	}
	for range 2 {
		if err := f.svc.CloseFingerprintIntakeForm(ctx, intake.ID); err != nil {
			t.Fatal(err)
		}
	}
	if !slices.Contains(f.forms.archived, approved.FormSessionID) {
		t.Fatalf("archived = %v", f.forms.archived)
	}
	var conflict ConflictError
	if _, err := f.svc.RejectFingerprintIntake(ctx, admin, intake.ID, ""); !errors.As(err, &conflict) || conflict.Key != "intake.finalized" {
		t.Fatalf("repeated reject = %v", err)
	}
}

// TestSessionReadsAreScopedToOrganization：会话读主机，资产（含关联资产）与路径只看得到本组织的；操作员读不限范围。
func TestSessionReadsAreScopedToOrganization(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	a, b := f.org(t, "ScopeA"), f.org(t, "ScopeB")
	ipA, ipB := randIP(), randIP()
	cert := randomHex(t, 32)
	resA, err := f.svc.UpsertAsset(ctx, admin, AssetWrite{OrganizationID: a, Observation: Observation{IP: &ipA, Port: 443, CertificateSHA256: cert}})
	if err != nil {
		t.Fatal(err)
	}
	resB, err := f.svc.UpsertAsset(ctx, admin, AssetWrite{OrganizationID: b, Observation: Observation{IP: &ipB, Port: 443, CertificateSHA256: cert}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetMemberHost(ctx, ipB, a); err == nil {
		t.Fatal("organization A read B's host")
	}
	if _, err := f.svc.GetMemberHost(ctx, ipA, a); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetMemberAsset(ctx, resB.Asset.ID, a); err == nil {
		t.Fatal("organization A read B's asset")
	}
	d, err := f.svc.GetMemberAsset(ctx, resA.Asset.ID, a)
	if err != nil || len(d.Related.ByCertificate) != 0 {
		t.Fatalf("scoped asset = %+v, %v; want B's asset filtered out of the related list", d.Related, err)
	}
	if op, err := f.svc.GetAsset(ctx, resA.Asset.ID, 0); err != nil || len(op.Related.ByCertificate) != 1 {
		t.Fatalf("operator read = %+v, %v; want the unscoped related asset", op.Related, err)
	}
}

// TestRelateTxRecordsOnlyNewRelationsAndRecordHostIsIdempotent：新关系记 host.updated，只刷新时间不记；全局库登记已有主机不记。
func TestRelateTxRecordsOnlyNewRelationsAndRecordHostIsIdempotent(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	d, created, err := f.recordHost(ctx, journal.Node(2), HostRegisterInput{Key: randDomain("rel"), SourceMethod: "survey"})
	if err != nil || !created {
		t.Fatal(err)
	}
	if _, created, err := f.recordHost(ctx, journal.Node(2), HostRegisterInput{Key: d.Key}); err != nil || created {
		t.Fatalf("repeat record = %v, %v", created, err)
	}
	ip, _, err := f.recordHost(ctx, journal.Node(2), HostRegisterInput{Key: randIP()})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := f.w.InTx(ctx, func(tx *journal.Tx) error { return f.svc.RelateTx(ctx, tx, journal.Node(2), RelationA, d.ID, ip.ID) }); err != nil {
			t.Fatal(err)
		}
	}
	if got := ops(f.entries(t, journal.KindHost, d.ID)); fmt.Sprint(got) != "[0:created 0:updated]" {
		t.Fatalf("journal = %v", got)
	}
	if err := f.w.InTx(ctx, func(tx *journal.Tx) error { return f.svc.RelateTx(ctx, tx, admin, RelationA, ip.ID, d.ID) }); err == nil {
		t.Fatal("an a relation from an IP was accepted")
	}
}

// TestResolveRefTxNumericRefsResolveOnlyToMembers：编号引用（ocellus:host:<id>、ocellus:asset:<id>）只认组织已看得到的（成员主机与
// 它上面的资产），别的组织的，世界库里的与不存在的都略过（host.notMember），不报错，不入组织；地址引用经入组织闸门（排除的略过，不写主机）。
func TestResolveRefTxNumericRefsResolveOnlyToMembers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "Refs")
	ip := randIP()
	world, err := f.svc.RecordObservation(ctx, admin, Observation{IP: &ip, Port: 5432})
	if err != nil {
		t.Fatal(err)
	}
	mine := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, Origin: journal.OriginRegister}).Host
	mineIP := mine.IP
	mineAsset, err := f.svc.RecordObservation(ctx, admin, Observation{IP: &mineIP, Port: 22})
	if err != nil {
		t.Fatal(err)
	}
	fresh, bad, domain := randIP(), randIP(), randDomain("ref")
	f.exclude(t, org, bad)
	other, _, err := f.recordHost(ctx, admin, HostRegisterInput{Key: randIP()})
	if err != nil {
		t.Fatal(err)
	}
	foreign := []string{fmt.Sprintf("ocellus:asset:%d", world.Asset.ID), fmt.Sprintf("ocellus:host:%d", other.ID), "ocellus:asset:999999999999",
		"ocellus:host:999999999999"}
	refs := append(slices.Clone(foreign), fmt.Sprintf("ocellus:asset:%d", mineAsset.Asset.ID), fmt.Sprintf("ocellus:host:%d", mine.ID),
		fresh+":8443", bad+":80", domain, ip+":5432")
	results := map[string]RefResult{}
	err = f.w.InTx(ctx, func(tx *journal.Tx) error {
		for _, ref := range refs {
			r, err := f.svc.ResolveRefTx(ctx, tx, admin, org, 0, ref, journal.OriginFindingRef)
			if err != nil {
				return fmt.Errorf("%s: %w", ref, err)
			}
			results[ref] = r
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range foreign {
		if r := results[ref]; r.Asset != nil || r.HostID != 0 || refusedKey(r.Refused) != "host.notMember" {
			t.Fatalf("foreign numeric ref %s = %+v, want skipped as host.notMember", ref, r)
		}
	}
	if ok, _ := f.svc.IsMember(ctx, org, other.ID); ok {
		t.Fatal("a numeric host reference pulled a world host into the organization")
	}
	if r := results[fmt.Sprintf("ocellus:asset:%d", mineAsset.Asset.ID)]; r.Asset == nil || r.Asset.ID != mineAsset.Asset.ID || r.HostID != mine.ID || r.Refused != nil {
		t.Fatalf("member asset id ref = %+v", r)
	}
	if r := results[fmt.Sprintf("ocellus:host:%d", mine.ID)]; r.HostID != mine.ID || r.Refused != nil {
		t.Fatalf("member host id ref = %+v", r)
	}
	if r := results[fresh+":8443"]; r.Asset == nil || r.Asset.Port != 8443 {
		t.Fatalf("new host:port ref = %+v", r)
	}
	if r := results[bad+":80"]; r.Asset != nil || refusedKey(r.Refused) != "exclusion.matched" {
		t.Fatalf("excluded ref = %+v", r)
	}
	if _, err := f.svc.HostByKey(ctx, bad); err == nil {
		t.Fatal("the excluded reference wrote a host")
	}
	for _, ref := range []string{domain, ip + ":5432"} {
		r := results[ref]
		if ok, _ := f.svc.IsMember(ctx, org, r.HostID); r.HostID == 0 || !ok {
			t.Fatalf("address ref %s = %+v, want it admitted", ref, r)
		}
	}
	if r := results[ip+":5432"]; r.Asset == nil || r.Asset.ID != world.Asset.ID {
		t.Fatalf("address ref to an existing asset = %+v, want asset %d", r, world.Asset.ID)
	}
	priv, _, err := f.svc.UpsertNetwork(ctx, admin, NetworkUpsertInput{OrganizationID: org, Slug: fmt.Sprintf("ref-priv-%d", time.Now().UnixNano()), Name: "RefPriv"})
	if err != nil {
		t.Fatal(err)
	}
	var privRes RefResult
	if err := f.w.InTx(ctx, func(tx *journal.Tx) error {
		var err error
		privRes, err = f.svc.ResolveRefTx(ctx, tx, admin, org, priv.ID, "10.99.0.5", journal.OriginResourceRef)
		return err
	}); err != nil || privRes.Refused != nil || privRes.HostID == 0 {
		t.Fatalf("private IP ref with explicit network_id = %+v (%v), want admitted host", privRes, err)
	}
	if h, err := f.svc.FindHostInNetwork(ctx, priv.ID, "10.99.0.5"); err != nil || h == nil || h.ID != privRes.HostID {
		t.Fatalf("admitted private host = %+v (%v), want ID %d in plane %d", h, err, privRes.HostID, priv.ID)
	}
}

// TestAdmitDerivedHoldsItsSourceAgainstRemoval：派生入组织在提交前锁住来源主机的条目，并发移出来源的事务等它提交后再按可达性清理，
// 派生条目不会留在一个已不在组织里的来源下。
func TestAdmitDerivedHoldsItsSourceAgainstRemoval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitRace")
	src := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("src")}, Origin: journal.OriginRegister}).Host
	var derived Host
	removed := make(chan error, 1)
	err := f.w.InTx(ctx, func(tx *journal.Tx) error {
		res, err := f.svc.AdmitTx(ctx, tx, admin, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, SourceHostID: src.ID, Origin: journal.OriginResolve})
		if err != nil || !res.Joined {
			return fmt.Errorf("derived admit = %+v, %v", res, err)
		}
		derived = res.Host
		go func() {
			_, err := f.svc.RemoveHost(ctx, admin, org, src.Key)
			removed <- err
		}()
		time.Sleep(300 * time.Millisecond)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.svc.IsMember(ctx, org, derived.ID); ok {
		t.Fatal("the derived host stayed a member after its source left")
	}
}

// TestAdmitDerivedFromItselfWritesNothing：来源就是目标（探针观测的正是被探测的主机）时，成员主机什么也不写（不升级成 registered），
// 不是成员时与别的派生一样拒绝（host.sourceNotMember）。
func TestAdmitDerivedFromItselfWritesNothing(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "AdmitSelf")
	root := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("root")}}).Host
	h := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, SourceHostID: root.ID, Origin: journal.OriginResolve}).Host
	before := len(f.entries(t, journal.KindHost, h.ID))
	res := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{ID: h.ID}, SourceHostID: h.ID, Origin: journal.OriginProbeDiscovered})
	if res.Joined || res.Sourced || res.Host.ID != h.ID {
		t.Fatalf("self-derived admit of a member = %+v, want a no-op", res)
	}
	if got := f.entries(t, journal.KindHost, h.ID); len(got) != before {
		t.Fatalf("journal = %v, want nothing new", ops(got))
	}
	rows, err := f.svc.ListHosts(ctx, HostFilter{OrganizationID: org, Query: h.IP})
	if err != nil || len(rows.Items) != 1 || rows.Items[0].Membership.Source != SourceDerived {
		t.Fatalf("membership = %+v, %v; want it still derived", rows.Items, err)
	}
	stranger, _, err := f.recordHost(ctx, admin, HostRegisterInput{Key: randIP()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Admit(ctx, admin, AdmitInput{OrganizationID: org, Target: HostRef{ID: stranger.ID}, SourceHostID: stranger.ID}); !errors.As(err, new(InvalidError)) {
		t.Fatalf("self-derived admit of a non-member = %v, want host.sourceNotMember", err)
	}
	if ok, _ := f.svc.IsMember(ctx, org, stranger.ID); ok {
		t.Fatal("a host derived from itself joined")
	}
}

// TestRemoveHostTakesItsLocalPlaneMembers：移出宿主机时，组织在它局部平面上的成员（登记的也算）一并离开，只从它们派生的公网主机随之清理；
// 参与方收到全部离开的主机，局部平面上的记 host.left {via: local_plane}。
func TestRemoveHostTakesItsLocalPlaneMembers(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "RemoveLocal")
	h := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}}).Host
	local, err := f.svc.EnsureLocalPlane(ctx, admin, org, h.ID)
	if err != nil {
		t.Fatal(err)
	}
	loop := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: local.Key + "/127.0.0.1"}, Origin: journal.OriginRegister}).Host
	next := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("via-loop")}, SourceHostID: loop.ID, Origin: journal.OriginProbeDiscovered}).Host
	res, err := f.svc.RemoveHost(ctx, admin, org, h.Key)
	if err != nil {
		t.Fatal(err)
	}
	var left []int64
	for _, x := range res.Left {
		left = append(left, x.ID)
	}
	slices.Sort(left)
	want := []int64{h.ID, loop.ID, next.ID}
	slices.Sort(want)
	if !slices.Equal(left, want) || len(res.Pruned) != 0 {
		t.Fatalf("remove = %+v, want hosts %v to leave", res, want)
	}
	last := f.leaving.calls[len(f.leaving.calls)-1]
	for _, id := range want {
		if !slices.Contains(last, id) {
			t.Fatalf("participant got %v, want %v", last, want)
		}
		if ok, _ := f.svc.IsMember(ctx, org, id); ok {
			t.Fatalf("host %d is still a member", id)
		}
	}
	for id, via := range map[int64]string{h.ID: "removed", loop.ID: "local_plane", next.ID: "unrooted"} {
		got := f.entries(t, journal.KindHost, id)
		if e := got[len(got)-1].Entry; e.Op != journal.OpLeft || e.Detail["via"] != via {
			t.Fatalf("host %d last entry = %+v, want left via %s", id, e, via)
		}
	}
}

// actorOf 是指纹录入的流水里第一条 op 条目的发起人编号（谁在何时审批只记在流水里）。
func (f *fixture) actorOf(t *testing.T, id int64, op journal.Op) string {
	t.Helper()
	for _, c := range f.entries(t, journal.KindFingerprintIntake, id) {
		if c.Entry.Op == op {
			return c.Entry.Actor.ID
		}
	}
	return ""
}
