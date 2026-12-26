package asset

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/publicsuffix"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

const ApexNone = "none"

// Apex 返回域名的可注册根域（eTLD+1），无法识别时返回原域名。
func Apex(domain string) string {
	if apex, err := publicsuffix.EffectiveTLDPlusOne(domain); err == nil {
		return apex
	}
	return domain
}

// HostGroup 为按根域分组的主机统计（无关联域名的 IP 归入 ApexNone）；关联多个根域的 IP 计入对应各组。
type HostGroup struct {
	Key     string `json:"key"`
	Hosts   int    `json:"hosts"`
	Domains int    `json:"domains"`
	IPs     int    `json:"ips"`
	Assets  int64  `json:"assets"`
}

// HostTotals 为分组前的去重汇总计数及前 facetTop 个 ASN/国家分布；Unsurveyed 为从未完成测绘的主机数。
type HostTotals struct {
	Hosts      int         `json:"hosts"`
	Domains    int         `json:"domains"`
	IPs        int         `json:"ips"`
	WithAssets int         `json:"with_assets"`
	Unsurveyed int         `json:"unsurveyed"`
	Assets     int64       `json:"assets"`
	ASNs       []HostFacet `json:"asns"`
	Countries  []HostFacet `json:"countries"`
}

type HostFacet struct {
	Key   string `json:"key"`
	Label string `json:"label,omitempty"`
	Hosts int    `json:"hosts"`
}

const facetTop = 5

func topFacets(m map[string]*HostFacet) []HostFacet {
	out := make([]HostFacet, 0, len(m))
	for _, f := range m {
		out = append(out, *f)
	}
	slices.SortFunc(out, func(a, b HostFacet) int { return cmp.Or(cmp.Compare(b.Hosts, a.Hosts), cmp.Compare(a.Key, b.Key)) })
	return out[:min(len(out), facetTop)]
}

type hostBrief struct {
	id       int64
	key      string
	kind     string
	assets   int64
	surveyed bool
	asn      *int64
	asnName  string
	country  string
	groups   []string
}

func (s *store) hostBriefs(ctx context.Context, f HostFilter) ([]hostBrief, error) {
	w, err := f.where()
	if err != nil {
		return nil, err
	}
	where := ""
	if len(w.Conds) > 0 {
		where = " WHERE " + strings.Join(w.Conds, " AND ")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT h.id, h.key, h.kind, `+hostAssetCountSQL+`, COALESCE(h.scanned_at, h.probed_at) IS NOT NULL, h.asn, COALESCE(h.asn_name, ''), COALESCE(h.country, '') FROM hosts h`+where, w.Args...)
	if err != nil {
		return nil, err
	}
	out := []hostBrief{}
	ips := map[int64]int{}
	for rows.Next() {
		var b hostBrief
		if err := rows.Scan(&b.id, &b.key, &b.kind, &b.assets, &b.surveyed, &b.asn, &b.asnName, &b.country); err != nil {
			rows.Close()
			return nil, err
		}
		if b.kind == HostKindDomain {
			addr := b.key
			if _, tail, ok := strings.Cut(addr, "/"); ok {
				addr = tail
			}
			b.groups = []string{Apex(addr)}
		} else {
			ips[b.id] = len(out)
		}
		out = append(out, b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ips) > 0 {
		ids := make([]int64, 0, len(ips))
		for id := range ips {
			ids = append(ids, id)
		}
		rel, err := s.db.QueryContext(ctx, `
			SELECT r.target_host_id, a.key
			FROM host_relations r JOIN hosts a ON a.id = r.host_id
			WHERE a.kind = 'domain' AND r.target_host_id = ANY($1)
			UNION ALL
			SELECT r.host_id, b.key
			FROM host_relations r JOIN hosts b ON b.id = r.target_host_id
			WHERE r.kind = 'cert' AND b.kind = 'domain' AND r.host_id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		for rel.Next() {
			var id int64
			var domain string
			if err := rel.Scan(&id, &domain); err != nil {
				rel.Close()
				return nil, err
			}
			b := &out[ips[id]]
			if apex := Apex(domain); !slices.Contains(b.groups, apex) {
				b.groups = append(b.groups, apex)
			}
		}
		rel.Close()
		if err := rel.Err(); err != nil {
			return nil, err
		}
	}
	for i := range out {
		if len(out[i].groups) == 0 {
			out[i].groups = []string{ApexNone}
		}
	}
	return out, nil
}

// HostGroups 按根域聚合主机（按资产数降序，ApexNone 置底）并返回分组前汇总。
func (s *store) HostGroups(ctx context.Context, f HostFilter) ([]HostGroup, HostTotals, error) {
	briefs, err := s.hostBriefs(ctx, f)
	if err != nil {
		return nil, HostTotals{}, err
	}
	var totals HostTotals
	byKey := map[string]*HostGroup{}
	asns, countries := map[string]*HostFacet{}, map[string]*HostFacet{}
	count := func(m map[string]*HostFacet, key, label string) {
		if key == "" {
			return
		}
		if m[key] == nil {
			m[key] = &HostFacet{Key: key, Label: label}
		}
		m[key].Hosts++
	}
	for _, b := range briefs {
		if b.kind == HostKindIP {
			if b.asn != nil {
				count(asns, "AS"+strconv.FormatInt(*b.asn, 10), b.asnName)
			}
			count(countries, b.country, "")
		}
		totals.Hosts++
		totals.Assets += b.assets
		if b.assets > 0 {
			totals.WithAssets++
		}
		if !b.surveyed {
			totals.Unsurveyed++
		}
		if b.kind == HostKindDomain {
			totals.Domains++
		} else {
			totals.IPs++
		}
		for _, key := range b.groups {
			g := byKey[key]
			if g == nil {
				g = &HostGroup{Key: key}
				byKey[key] = g
			}
			g.Hosts++
			g.Assets += b.assets
			if b.kind == HostKindDomain {
				g.Domains++
			} else {
				g.IPs++
			}
		}
	}
	totals.ASNs, totals.Countries = topFacets(asns), topFacets(countries)
	groups := make([]HostGroup, 0, len(byKey))
	for _, g := range byKey {
		groups = append(groups, *g)
	}
	slices.SortFunc(groups, func(a, b HostGroup) int {
		return cmp.Or(
			cmp.Compare(boolRank(a.Key == ApexNone), boolRank(b.Key == ApexNone)),
			cmp.Compare(b.Assets, a.Assets),
			cmp.Compare(b.Hosts, a.Hosts),
			cmp.Compare(a.Key, b.Key),
		)
	})
	return groups, totals, nil
}

func (s *store) listHostGroup(ctx context.Context, f HostFilter) (httpx.Page[HostRow], error) {
	briefs, err := s.hostBriefs(ctx, f)
	if err != nil {
		return httpx.Page[HostRow]{}, err
	}
	members := slices.DeleteFunc(briefs, func(b hostBrief) bool { return !slices.Contains(b.groups, f.Apex) })
	slices.SortFunc(members, func(a, b hostBrief) int {
		return cmp.Or(
			cmp.Compare(boolRank(a.kind == HostKindIP), boolRank(b.kind == HostKindIP)),
			cmp.Compare(b.assets, a.assets),
			cmp.Compare(a.key, b.key),
		)
	})
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	limit = min(limit, 200)
	page := httpx.Page[HostRow]{Items: []HostRow{}, Total: len(members)}
	from := min(max(f.Offset, 0), len(members))
	window := members[from:min(from+limit, len(members))]
	if len(window) == 0 {
		return page, nil
	}
	ids := make([]int64, len(window))
	for i, b := range window {
		ids[i] = b.id
	}
	rows, err := s.hostRows(ctx, `h.id = ANY($1)`, []any{ids}, f.OrganizationID)
	if err != nil {
		return page, err
	}
	slices.SortFunc(rows, func(a, b HostRow) int { return cmp.Compare(slices.Index(ids, a.ID), slices.Index(ids, b.ID)) })
	page.Items = rows
	return page, nil
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}
