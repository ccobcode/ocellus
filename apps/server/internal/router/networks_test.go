package router

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func TestNetworkLedgerCountsOrganizationHostsOnPublic(t *testing.T) {
	e := newE2E(t)
	ctx := context.Background()
	org := e.org(t, "network-host-counts")
	us := time.Now().UnixNano() / 1000
	e.member(t, org.ID, 0, fmt.Sprintf("198.19.%d.%d", us%250, 1+us/250%250))
	if _, _, err := e.svc.Assets.RecordHost(ctx, admin, asset.HostRegisterInput{Key: fmt.Sprintf("198.19.%d.%d", (us+1)%250, 1+(us+1)/250%250)}); err != nil {
		t.Fatal(err)
	}
	publicHosts := func(query string) int64 {
		var rows httpx.Page[wiring.NetworkView]
		if code := e.do(t, "GET", "/api/v1/networks"+query, nil, &rows); code != http.StatusOK {
			t.Fatalf("GET /api/v1/networks%s = %d", query, code)
		}
		for _, n := range rows.Items {
			if n.ID == asset.PublicNetworkID {
				return n.Hosts
			}
		}
		t.Fatalf("GET /api/v1/networks%s lists no public plane", query)
		return 0
	}
	if n := publicHosts(fmt.Sprintf("?organization_id=%d", org.ID)); n != 1 {
		t.Fatalf("organization ledger counts %d public hosts, want its 1", n)
	}
	if n := publicHosts(""); n < 2 {
		t.Fatalf("global ledger counts %d public hosts, want every public host (at least 2)", n)
	}
}
