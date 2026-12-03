package router

import (
	"net/http"

	"github.com/ccobcode/ocellus/internal/bridge"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func mountBridges(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/bridges/health", func(w http.ResponseWriter, r *http.Request) {
		httpx.OK(w, d.Bridges.Health(r.Context()))
	})

	mux.HandleFunc("GET /api/v1/bridges/effective", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		if q.Fail(w) {
			return
		}
		if orgID > 0 {
			if _, err := d.Organizations.Get(r.Context(), orgID); err != nil {
				organizationErrors.Fail(w, err)
				return
			}
		}
		eff, err := d.Bridges.Effective(r.Context(), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		view, err := d.EffectiveBridgeViews(r.Context(), eff)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, view)
	})

	mux.HandleFunc("GET /api/v1/bridges", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		rawOrg := q.Get("organization_id")
		var orgID int64
		globalOnly := false
		if rawOrg == "0" || rawOrg == "global" {
			globalOnly = true
		} else if rawOrg != "" {
			orgID = q.ID("organization_id")
		}
		if q.Fail(w) {
			return
		}
		incGlobal := q.Get("include_global") == "true" || q.Get("include_global") == "1"
		f := bridge.Filter{
			OrganizationID: orgID,
			GlobalOnly:     globalOnly,
			IncludeGlobal:  incGlobal,
			Status:         q.Get("status"),
			Query:          q.Get("q"),
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		}
		if raw := q.Get("expose"); raw != "" {
			v := raw == "true" || raw == "1"
			f.Expose = &v
		}
		page, err := d.Bridges.List(r.Context(), f)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		views, err := d.BridgeViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.BridgeView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("POST /api/v1/bridges", func(w http.ResponseWriter, r *http.Request) {
		var in bridge.CreateInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Bridges.Create(r.Context(), operator(r), in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		writeBridge(w, r, d, item, http.StatusCreated)
	})

	mux.HandleFunc("GET /api/v1/bridges/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Bridges.Get(r.Context(), 0, id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		writeBridge(w, r, d, item, http.StatusOK)
	})

	mux.HandleFunc("PUT /api/v1/bridges/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in bridge.UpdateInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Bridges.Update(r.Context(), operator(r), id, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		writeBridge(w, r, d, item, http.StatusOK)
	})

	mux.HandleFunc("DELETE /api/v1/bridges/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Bridges.Delete(r.Context(), operator(r), 0, id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	mux.HandleFunc("GET /api/v1/bridges/{id}/token", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		tv, err := d.Bridges.GetToken(r.Context(), operator(r), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, tv)
	})

	mux.HandleFunc("POST /api/v1/bridges/{id}/rotate-token", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if r.ContentLength != 0 && !httpx.DecodeStrict(w, r, &struct{}{}) {
			return
		}
		tv, err := d.Bridges.RotateToken(r.Context(), operator(r), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, tv)
	})

	mux.HandleFunc("POST /api/v1/bridges/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in struct {
			Target string `json:"target"`
		}
		if r.ContentLength != 0 && !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Bridges.Test(r.Context(), operator(r), 0, id, in.Target)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, res)
	})
}

func writeBridge(w http.ResponseWriter, r *http.Request, d Deps, b bridge.Bridge, status int) {
	views, err := d.BridgeViews(r.Context(), []bridge.Bridge{b})
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	if status == http.StatusCreated {
		httpx.Created(w, views[0])
		return
	}
	httpx.OK(w, views[0])
}
