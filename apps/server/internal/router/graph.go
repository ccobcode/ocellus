package router

import (
	"net/http"
	"strconv"

	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var graphErrors = httpx.Errors{{Err: wiring.ErrGraphNode, Status: http.StatusNotFound}}

func mountGraph(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/graph/topology", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		focus := q.Get("focus")
		if q.Fail(w) {
			return
		}
		if orgID > 0 {
			if _, err := d.Organizations.Get(r.Context(), orgID); err != nil {
				organizationErrors.Fail(w, err)
				return
			}
		}
		out, err := d.Topology(r.Context(), orgID, focus)
		if err != nil {
			graphErrors.Fail(w, err)
			return
		}
		httpx.OK(w, out)
	})
	reader := func(w http.ResponseWriter, r *http.Request, q *httpx.Params) (wiring.Graph, int64, bool) {
		orgID := q.ID("organization_id")
		if q.Fail(w) {
			return wiring.Graph{}, 0, false
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id < 0 {
			graphErrors.Fail(w, wiring.ErrGraphNode)
			return wiring.Graph{}, 0, false
		}
		if orgID > 0 {
			if _, err := d.Organizations.Get(r.Context(), orgID); err != nil {
				organizationErrors.Fail(w, err)
				return wiring.Graph{}, 0, false
			}
		}
		return d.Graph(orgID), id, true
	}
	mux.HandleFunc("GET /api/v1/graph/{kind}/{id}/links", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		offset := q.Int("offset", 0)
		rel, dir, end := q.Get("rel"), q.Get("dir"), q.Get("end")
		if dir != "out" && dir != "in" {
			q.Invalid("dir")
		}
		g, id, ok := reader(w, r, q)
		if !ok {
			return
		}
		out, err := g.Page(r.Context(), r.PathValue("kind"), id, rel, dir, end, offset)
		if err != nil {
			graphErrors.Fail(w, err)
			return
		}
		httpx.OK(w, out)
	})
}
