package asset

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/netip"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
)

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL test")
	}
	db, err := pgdb.Open(context.Background(), dsn)
	if err != nil {
		t.Fatalf("open pgdb: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func randomHex(t *testing.T, n int) string {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

// TestStoreTextArraysRoundTrip 走一遍 TEXT[] 列的写入与各条读取路径 (assets 视图, 主机详情, 资产详情与关联查询的 ID 列表),
// 元素里的逗号, 引号与反斜杠原样往返.
func TestStoreTextArraysRoundTrip(t *testing.T) {
	f := newFixture(t)
	db, st := f.db, f.svc.store
	ctx := context.Background()

	n := time.Now().UnixNano()
	ip := fmt.Sprintf("198.18.%d.%d", (n>>8)&255, n&255)
	suffix := fmt.Sprintf("arrays-%d.test", n)
	site1, site2 := "a."+suffix, "b."+suffix
	certSHA := randomHex(t, 32)
	iconHash := n & 0x7fffffff
	cleanup := func() {
		bg := context.Background()
		_, _ = db.ExecContext(bg, `DELETE FROM hosts WHERE key IN ($1, $2, $3)`, ip, site1, site2)
		_, _ = db.ExecContext(bg, `DELETE FROM certificates WHERE sha256 = $1`, certSHA)
	}
	cleanup()
	t.Cleanup(cleanup)

	sans := []string{"a," + suffix, `q"uote.` + suffix, `back\slash`, "{brace}", "NULL"}
	tech := []string{"nginx", `x,y "z"`, " nginx ", ""}
	upsert := func(o Observation) Asset {
		t.Helper()
		res, err := f.svc.RecordObservation(ctx, admin, o)
		if err != nil {
			t.Fatalf("upsert %+v: %v", o, err)
		}
		return res.Asset
	}
	endpoint := upsert(Observation{
		IP: &ip, Port: 443, Security: "tls",
		CertificateSHA256: certSHA, CertificateSANs: slices.Clone(sans), Technologies: slices.Clone(tech), IconHash: &iconHash,
	})
	site := upsert(Observation{
		IP: &ip, Hostname: site1, Port: 443, Security: "tls",
		CertificateSHA256: certSHA, CertificateSANs: slices.Clone(sans), Technologies: slices.Clone(tech), IconHash: &iconHash,
	})
	upsert(Observation{Hostname: site2, Port: 443, IconHash: &iconHash})

	if endpoint.Kind != KindEndpoint || site.Kind != KindSite || endpoint.ID == site.ID {
		t.Fatalf("upserts = %s %d / %s %d, want an endpoint and a site with distinct asset IDs", endpoint.Kind, endpoint.ID, site.Kind, site.ID)
	}
	if site.Host != site1 || site.IP == nil || *site.IP != ip || endpoint.Host != ip {
		t.Fatalf("site host/ip = %s/%v, endpoint host = %s", site.Host, site.IP, endpoint.Host)
	}
	for _, r := range []Asset{endpoint, site} {
		if !slices.Equal(r.CertificateSANs, sans) {
			t.Errorf("%s certificate_sans = %q, want %q", r.Kind, r.CertificateSANs, sans)
		}
		if !slices.Contains(r.Technologies, `x,y "z"`) || slices.Contains(r.Technologies, "") || len(r.Technologies) < 2 {
			t.Errorf("%s technologies = %q, want trimmed, deduplicated %q", r.Kind, r.Technologies, tech[:2])
		}
	}

	h, err := st.GetHost(ctx, ip, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Endpoints) != 1 || h.Endpoints[0].Certificate == nil || !slices.Equal(h.Endpoints[0].Certificate.SANs, sans) {
		t.Fatalf("host endpoints = %+v, want one endpoint with SANs %q", h.Endpoints, sans)
	}
	if len(h.Sites) != 1 || h.Sites[0].Hostname != site1 || !slices.Contains(h.Sites[0].Technologies, `x,y "z"`) {
		t.Fatalf("host sites = %+v, want %s served by the IP", h.Sites, site1)
	}
	// 主机自己的端点与站点被排除, 只剩另一个同图标的站点.
	if len(h.Related.ByIcon) != 1 || h.Related.ByIcon[0].Hostname != site2 {
		t.Errorf("host related by icon = %+v, want only %s", h.Related.ByIcon, site2)
	}

	d, err := st.GetAsset(ctx, site.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if d.Asset.Certificate == nil || !slices.Equal(d.Asset.Certificate.SANs, sans) || !slices.Contains(d.Asset.Technologies, `x,y "z"`) {
		t.Errorf("asset detail cert = %+v, technologies = %q", d.Asset.Certificate, d.Asset.Technologies)
	}
	if d.Host.Key != site1 || len(d.IPs) != 1 || d.IPs[0].IP != ip {
		t.Errorf("asset detail host = %s, ips = %+v", d.Host.Key, d.IPs)
	}
	var kinds []string
	for _, it := range d.Related.ByIcon {
		kinds = append(kinds, it.Kind+":"+it.Hostname)
	}
	slices.Sort(kinds)
	if want := []string{"endpoint:", "site:" + site2}; !slices.Equal(kinds, want) {
		t.Errorf("site related by icon = %q, want %q", kinds, want)
	}

	bare, err := st.GetAsset(ctx, d.Related.ByIcon[slices.IndexFunc(d.Related.ByIcon, func(it RelatedItem) bool { return it.Kind == "site" })].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if bare.Asset.Technologies == nil {
		t.Errorf("empty technologies scanned as nil, want an empty slice (JSON [])")
	}
}

// TestRecordObservationKeepsWhatItDoesNotSay: 已有的资产按观测合并: 没给的字段 (security, status, 横幅, 标签) 保留原值, 给了的
// 覆盖. 端点与站点一样.
func TestRecordObservationKeepsWhatItDoesNotSay(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()

	n := time.Now().UnixNano()
	ip := fmt.Sprintf("198.19.%d.%d", (n>>8)&255, n&255)
	site := fmt.Sprintf("merge-%d.test", n)
	tag := fmt.Sprintf("merge-tech-%d", n)
	cleanup := func() {
		_, _ = f.db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2)`, ip, site)
	}
	cleanup()
	t.Cleanup(cleanup)

	type view struct {
		protocol, security, status, banner, title string
		tagged                                    bool
	}
	for _, target := range []struct {
		name string
		set  func(*Observation)
	}{
		{"endpoint", func(o *Observation) { o.IP = &ip }},
		{"site", func(o *Observation) { o.Hostname = site }},
	} {
		upsert := func(o Observation) Asset {
			t.Helper()
			target.set(&o)
			o.Port = 8443
			res, err := f.svc.RecordObservation(ctx, admin, o)
			if err != nil {
				t.Fatalf("upsert %+v: %v", o, err)
			}
			return res.Asset
		}
		check := func(step string, r Asset, want view) {
			t.Helper()
			got := view{r.Protocol, r.Security, r.Status, r.RawBanner, r.HTTPTitle, slices.Contains(r.Technologies, tag)}
			if got != want {
				t.Errorf("%s %s: %+v, want %+v", target.name, step, got, want)
			}
		}
		check("first", upsert(Observation{
			Protocol: "https", Security: "tls", Status: "dead",
			RawBanner: "banner-1", HTTPTitle: "Title 1", Technologies: []string{tag},
		}), view{"https", "tls", "dead", "banner-1", "Title 1", true})
		check("partial", upsert(Observation{HTTPTitle: "Title 2"}),
			view{"https", "tls", "dead", "banner-1", "Title 2", true})
		check("explicit", upsert(Observation{Security: "plain", Status: "alive", RawBanner: "banner-3"}),
			view{"https", "plain", "alive", "banner-3", "Title 2", true})
	}
}

// TestHostRowRelationsLimitedPerHost: 关系在库里按主机截断到 rowRelationLimit 条, 最近看到的在前, 两个方向都算.
func TestHostRowRelationsLimitedPerHost(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	st := newStore(db)

	n := time.Now().UnixNano()
	ip := fmt.Sprintf("198.18.%d.%d", (n>>16)&255, (n>>8)&255)
	suffix := fmt.Sprintf("relations-%d.test", n)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key = $1 OR key LIKE $2`, ip, "%."+suffix)
	})
	target := testHost(t, st, ip, true)
	var domains []Host
	for i := range rowRelationLimit + 5 {
		d := testHost(t, st, fmt.Sprintf("d%02d.%s", i, suffix), false)
		if _, err := db.ExecContext(ctx, `INSERT INTO host_relations (kind, host_id, target_host_id) VALUES ($1, $2, $3)`, RelationA, d.ID, target.ID); err != nil {
			t.Fatal(err)
		}
		domains = append(domains, d)
	}
	// 越晚写的关系最近看到的时间越晚, 截断后留下最后写的那些.
	if _, err := db.ExecContext(ctx, `
		UPDATE host_relations SET last_seen_at = now() + (id - (SELECT min(id) FROM host_relations WHERE target_host_id = $1)) * interval '1 second'
		WHERE target_host_id = $1`, target.ID); err != nil {
		t.Fatal(err)
	}

	row, err := st.HostRow(ctx, target.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(row.Relations) != rowRelationLimit {
		t.Fatalf("target host has %d relations, want %d", len(row.Relations), rowRelationLimit)
	}
	newest := domains[len(domains)-1]
	if r := row.Relations[0]; r.Direction != "in" || r.HostID != newest.ID || r.Host != newest.Key || r.Kind != RelationA {
		t.Fatalf("first relation = %+v, want the newest one in from %s", r, newest.Key)
	}
	for i := 1; i < len(row.Relations); i++ {
		if row.Relations[i].LastSeenAt.After(row.Relations[i-1].LastSeenAt) {
			t.Fatalf("relations are not newest first: %+v", row.Relations)
		}
	}
	from, err := st.HostRow(ctx, domains[0].ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(from.Relations) != 1 || from.Relations[0].Direction != "out" || from.Relations[0].HostID != target.ID || from.Relations[0].Host != ip {
		t.Fatalf("source domain relations = %+v, want one out to %s", from.Relations, ip)
	}
	detail, err := st.GetHost(ctx, ip, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(detail.Relations) != len(domains) {
		t.Fatalf("host detail lists %d relations, want all %d", len(detail.Relations), len(domains))
	}
}

// testHost 用登记主机的同一段 SQL 在公网平面里建一台主机.
func testHost(t *testing.T, st *store, addr string, isIP bool) Host {
	t.Helper()
	h, _, err := registerHostTx(context.Background(), st.db, st.CDN, PublicNetworkID, addr, isIP, "", 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

// TestNewIPHostsCarryTheirCDNMark: 新登记的 IP 主机按 CDN 识别打上种类与服务商, 是 CDN 或 WAF 边缘时算边缘节点; 域名不查.
func TestNewIPHostsCarryTheirCDNMark(t *testing.T) {
	db := openTestDB(t)
	st := newStore(db)
	n := time.Now().UnixNano()
	edgeIP, plainIP := fmt.Sprintf("198.51.%d.%d", 101+(n>>8)%150, n&255), fmt.Sprintf("198.51.%d.%d", 101+(n>>8)%150, (n+1)&255)
	domain := fmt.Sprintf("cdn-%d.test", n)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM hosts WHERE key IN ($1, $2, $3)`, edgeIP, plainIP, domain)
	})
	st.CDN = func(a netip.Addr) (string, string) {
		if a.String() == edgeIP {
			return CDNKindCDN, "cloudflare"
		}
		return "", ""
	}
	if edge := testHost(t, st, edgeIP, true); !edge.Edge() || edge.CDN != "cloudflare" || edge.CDNKind != CDNKindCDN {
		t.Fatalf("edge IP host = %+v, want a cloudflare CDN edge", edge)
	}
	if plain := testHost(t, st, plainIP, true); plain.Edge() || plain.CDN != "" {
		t.Fatalf("plain IP host = %+v, want no CDN mark", plain)
	}
	if d := testHost(t, st, domain, false); d.Edge() || d.CDN != "" {
		t.Fatalf("domain host = %+v, want no CDN mark", d)
	}
}
