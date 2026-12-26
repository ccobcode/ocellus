package asset

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/journal"
)

// TestDerivationListsEveryWayInWithItsRelations：一台主机的每条来路（登记，由哪台主机派生）一条，先进的在前，派生的来路带着
// 两台主机之间的关系（不分方向）；只读给的组织。
func TestDerivationListsEveryWayInWithItsRelations(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	org := f.org(t, "Derivation")
	other := f.org(t, "DerivationOther")
	domain := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("seed")}, Origin: journal.OriginRegister}).Host
	cdn := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randDomain("cdn")}, Origin: journal.OriginRegister}).Host
	ip := f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: randIP()}, Origin: journal.OriginResolve, SourceHostID: domain.ID}).Host
	f.admit(t, AdmitInput{OrganizationID: org, Target: HostRef{Key: ip.Key}, Origin: journal.OriginDerive, SourceHostID: cdn.ID})
	f.admit(t, AdmitInput{OrganizationID: other, Target: HostRef{Key: randDomain("elsewhere")}, Origin: journal.OriginRegister})
	for _, r := range []struct {
		kind     string
		from, to int64
	}{{"a", domain.ID, ip.ID}, {"origin", cdn.ID, ip.ID}, {"a", ip.ID, cdn.ID}} {
		if _, err := f.db.ExecContext(ctx, `INSERT INTO host_relations (kind, host_id, target_host_id) VALUES ($1, $2, $3)
			ON CONFLICT DO NOTHING`, r.kind, r.from, r.to); err != nil {
			t.Fatal(err)
		}
	}

	got, err := f.svc.Derivation(ctx, org)
	if err != nil {
		t.Fatal(err)
	}
	type way struct {
		host, source int64
		relations    string
	}
	var ways []way
	for _, e := range got.Entries {
		if e.OrganizationID != org {
			t.Fatalf("entry of organization %d in organization %d's derivation", e.OrganizationID, org)
		}
		ways = append(ways, way{e.HostID, e.SourceHostID, strings.Join(e.Relations, ",")})
	}
	want := []way{{domain.ID, 0, ""}, {cdn.ID, 0, ""}, {ip.ID, domain.ID, "a"}, {ip.ID, cdn.ID, "a,origin"}}
	if !slices.Equal(ways, want) {
		t.Fatalf("entries = %+v, want %+v", ways, want)
	}
	var keys []string
	for _, h := range got.Hosts {
		keys = append(keys, h.Key)
	}
	slices.Sort(keys)
	wantKeys := []string{domain.Key, cdn.Key, ip.Key}
	slices.Sort(wantKeys)
	if !slices.Equal(keys, wantKeys) {
		t.Fatalf("hosts = %v, want %v", keys, wantKeys)
	}
}
