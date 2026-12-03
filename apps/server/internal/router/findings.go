package router

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/finding"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

const noneKey = "none"

// findingFilter 解析漏洞列表, 分组与汇总共用的筛选; empty 为真表示条件必然命中零条.
func findingFilter(ctx context.Context, q *httpx.Params, assets *asset.Service) (f finding.Filter, empty bool, err error) {
	f = finding.Filter{
		OrganizationID: q.ID("organization_id"),
		Severity:       q.Get("severity"),
		Category:       q.Get("category"),
		Status:         q.Get("status"),
		Query:          q.Get("q"),
	}
	var assetIDs []int64
	for _, part := range strings.Split(q.Get("asset_id"), ",") {
		if part = strings.TrimSpace(part); part == "" {
			continue
		}
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id <= 0 {
			q.Invalid("asset_id")
			break
		}
		assetIDs = append(assetIDs, id)
	}
	switch host := q.Get("host"); host {
	case "":
	case noneKey:
		f.NoAssets = true
	default:
		h, err := assets.HostByKey(ctx, host)
		if errors.As(err, new(asset.NotFoundError)) {
			return f, true, nil
		}
		if err != nil {
			return f, false, err
		}
		rows, _, err := assets.HostAssets(ctx, h.ID, 0)
		if err != nil {
			return f, false, err
		}
		for _, a := range rows {
			f.AssetIDs = append(f.AssetIDs, a.ID)
		}
		f.HostIDs = []int64{h.ID}
	}
	if len(assetIDs) > 0 {
		if f.HostIDs != nil {
			assetIDs = slices.DeleteFunc(assetIDs, func(id int64) bool { return !slices.Contains(f.AssetIDs, id) })
			if len(assetIDs) == 0 {
				return f, true, nil
			}
		}
		f.AssetIDs, f.HostIDs = assetIDs, nil
	}
	return f, false, nil
}

type findingGroup struct {
	Key        string         `json:"key"`
	Label      string         `json:"label"`
	Total      int            `json:"total"`
	Severities map[string]int `json:"severities"`
}

type findingSummary struct {
	Total             int            `json:"total"`
	Severities        map[string]int `json:"severities"`
	Categories        map[string]int `json:"categories"`
	Statuses          map[string]int `json:"statuses"`
	Open              map[string]int `json:"open"`
	OpenHosts         int            `json:"open_hosts"`
	OpenAssets        int            `json:"open_assets"`
	OpenOrganizations int            `json:"open_organizations"`
}

func assetHosts(ctx context.Context, assets *asset.Service, ids []int64) (map[int64]string, error) {
	refs, err := assets.AssetRefs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(refs))
	for _, r := range refs {
		out[r.ID] = r.Host
	}
	return out, nil
}

func findingHosts(ctx context.Context, d Deps, f finding.Filter, open bool) (map[int64]string, error) {
	ids, err := d.Findings.HostIDs(ctx, 0, f, open)
	if err != nil || len(ids) == 0 {
		return map[int64]string{}, err
	}
	hosts, err := d.Assets.Hosts(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(hosts))
	for _, h := range hosts {
		out[h.ID] = h.Key
	}
	return out, nil
}

func mountFindingGroups(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/findings/groups", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		by := q.Get("by")
		if by != "severity" && by != "category" && by != "host" && by != "organization" {
			q.Invalid("by")
		}
		f, empty, err := findingFilter(r.Context(), q, d.Assets)
		if q.Fail(w) {
			return
		}
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		groups := []findingGroup{}
		if empty {
			httpx.OK(w, map[string]any{"items": groups})
			return
		}
		byKey := map[string]*findingGroup{}
		put := func(key, severity string, n int) {
			g := byKey[key]
			if g == nil {
				g = &findingGroup{Key: key, Label: key, Severities: map[string]int{}}
				byKey[key] = g
			}
			g.Total += n
			g.Severities[severity] += n
		}
		if by == "host" {
			ids, err := d.Findings.AssetIDs(r.Context(), 0, f, false)
			if err != nil {
				findingErrors.Fail(w, err)
				return
			}
			hosts, err := assetHosts(r.Context(), d.Assets, ids)
			if err != nil {
				httpx.Internal(w, err)
				return
			}
			direct, err := findingHosts(r.Context(), d, f, false)
			if err != nil {
				httpx.Internal(w, err)
				return
			}
			tallies, err := d.Findings.HostTallies(r.Context(), 0, f, hosts, direct)
			if err != nil {
				findingErrors.Fail(w, err)
				return
			}
			for _, t := range tallies {
				put(cmp.Or(t.Host, noneKey), t.Severity, t.N)
			}
		} else {
			tallies, err := d.Findings.Tallies(r.Context(), 0, f)
			if err != nil {
				findingErrors.Fail(w, err)
				return
			}
			for _, t := range tallies {
				switch by {
				case "severity":
					put(t.Severity, t.Severity, t.N)
				case "category":
					put(t.Category, t.Severity, t.N)
				case "organization":
					put(strconv.FormatInt(t.OrganizationID, 10), t.Severity, t.N)
				}
			}
		}
		var orgNames map[int64]string
		if by == "organization" {
			var ids []int64
			for key := range byKey {
				if id, err := strconv.ParseInt(key, 10, 64); err == nil {
					ids = append(ids, id)
				}
			}
			if orgNames, err = d.Organizations.Names(r.Context(), ids); err != nil {
				httpx.Internal(w, err)
				return
			}
		}
		for _, g := range byKey {
			if id, err := strconv.ParseInt(g.Key, 10, 64); err == nil && orgNames[id] != "" {
				g.Label = orgNames[id]
			}
			groups = append(groups, *g)
		}
		sevRank := func(s string) int { return slices.Index(finding.Severities, s) }
		worst := func(g findingGroup) int {
			for i, s := range finding.Severities {
				if g.Severities[s] > 0 {
					return i
				}
			}
			return len(finding.Severities)
		}
		slices.SortFunc(groups, func(a, b findingGroup) int {
			if by == "severity" {
				return cmp.Compare(sevRank(a.Key), sevRank(b.Key))
			}
			// none 组置底, 其余按最高严重度与总数降序.
			return cmp.Or(
				cmp.Compare(boolInt(a.Key == noneKey), boolInt(b.Key == noneKey)),
				cmp.Compare(worst(a), worst(b)),
				cmp.Compare(b.Total, a.Total),
				cmp.Compare(a.Label, b.Label),
			)
		})
		httpx.OK(w, map[string]any{"items": groups})
	})

	mux.HandleFunc("GET /api/v1/findings/summary", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		f, empty, err := findingFilter(r.Context(), q, d.Assets)
		if q.Fail(w) {
			return
		}
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		sum := findingSummary{Severities: map[string]int{}, Categories: map[string]int{}, Statuses: map[string]int{}, Open: map[string]int{}}
		if empty {
			httpx.OK(w, sum)
			return
		}
		tallies, err := d.Findings.Tallies(r.Context(), 0, f)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		orgSet := map[int64]bool{}
		for _, t := range tallies {
			sum.Total += t.N
			sum.Severities[t.Severity] += t.N
			sum.Categories[t.Category] += t.N
			sum.Statuses[t.Status] += t.N
			if finding.Open(t.Status) {
				sum.Open[t.Severity] += t.N
				orgSet[t.OrganizationID] = true
			}
		}
		ids, err := d.Findings.AssetIDs(r.Context(), 0, f, true)
		if err != nil {
			findingErrors.Fail(w, err)
			return
		}
		hosts, err := assetHosts(r.Context(), d.Assets, ids)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		direct, err := findingHosts(r.Context(), d, f, true)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		hostSet := map[string]bool{}
		for _, h := range hosts {
			hostSet[h] = true
		}
		for _, h := range direct {
			hostSet[h] = true
		}
		sum.OpenHosts, sum.OpenAssets, sum.OpenOrganizations = len(hostSet), len(hosts), len(orgSet)
		httpx.OK(w, sum)
	})
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
