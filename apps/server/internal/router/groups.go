package router

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/resource"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type resourceGroup struct {
	Key      string         `json:"key"`
	Label    string         `json:"label"`
	Total    int            `json:"total"`
	Statuses map[string]int `json:"statuses"`
}

func resourceFilter(q *httpx.Params) resource.Filter {
	return resource.Filter{
		OrganizationID:   q.ID("organization_id"),
		HostID:           q.ID("host_id"),
		SourceHostID:     q.ID("source_host_id"),
		SourceResourceID: q.ID("source_resource_id"),
		Kind:             q.Get("kind"),
		Status:           q.Get("status"),
		Query:            q.Get("q"),
	}
}

func mountGroups(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/resources/groups", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		by := q.Get("by")
		if by != "kind" && by != "status" {
			q.Invalid("by")
		}
		f := resourceFilter(q)
		if q.Fail(w) {
			return
		}
		tallies, err := d.Resources.Tallies(r.Context(), 0, f)
		if err != nil {
			resourceErrors.Fail(w, err)
			return
		}
		byKey := map[string]*resourceGroup{}
		for _, t := range tallies {
			key := t.Status
			if by == "kind" {
				key = t.Kind
			}
			g := byKey[key]
			if g == nil {
				g = &resourceGroup{Key: key, Label: key, Statuses: map[string]int{}}
				byKey[key] = g
			}
			g.Total += t.N
			g.Statuses[t.Status] += t.N
		}
		groups := make([]resourceGroup, 0, len(byKey))
		for _, g := range byKey {
			groups = append(groups, *g)
		}
		slices.SortFunc(groups, func(a, b resourceGroup) int {
			if by == "kind" {
				return cmp.Compare(slices.Index(resource.Kinds, a.Key), slices.Index(resource.Kinds, b.Key))
			}
			return cmp.Compare(boolInt(a.Key != "valid"), boolInt(b.Key != "valid"))
		})
		httpx.OK(w, map[string]any{"items": groups})
	})

	mux.HandleFunc("GET /api/v1/hosts/groups", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		networkID := q.ID("network_id")
		limit, offset := q.Page(200, 200)
		if q.Fail(w) {
			return
		}
		page, totals, err := d.Assets.HostGroups(r.Context(), asset.HostFilter{
			Query:          q.Get("q"),
			NetworkID:      networkID,
			Kind:           q.Get("kind"),
			Source:         q.Get("source"),
			OrganizationID: orgID,
			Limit:          limit,
			Offset:         offset,
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]any{"items": page.Items, "total": page.Total, "totals": totals})
	})
}
