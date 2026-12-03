package router

import (
	"encoding/json"
	"net/http"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/probe"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func mountNetworks(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/networks", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		text, picked, limit := q.Get("q"), q.IDs("ids"), q.Int("limit", maxOptions)
		if limit > maxOptions {
			q.Invalid("limit")
		}
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.ListNetworks(r.Context(), asset.NetworkFilter{
			OrganizationID: orgID,
			Kind:           q.Get("kind"),
			Owner:          q.Get("owner"),
			Query:          text,
			IDs:            picked,
			Limit:          limit,
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		views, err := d.NetworkViews(r.Context(), orgID, page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, views)
	})

	mux.HandleFunc("POST /api/v1/networks", func(w http.ResponseWriter, r *http.Request) {
		var in asset.NetworkCreateInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, _, err := d.Assets.CreateNetwork(r.Context(), operator(r), in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.Created(w, item)
	})

	mux.HandleFunc("POST /api/v1/networks/{id}/assign", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in struct {
			OrganizationID int64 `json:"organization_id"`
			AdmitHosts     bool  `json:"admit_hosts"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Assets.AssignNetwork(r.Context(), operator(r), id, in.OrganizationID, in.AdmitHosts)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, res)
	})

	mux.HandleFunc("GET /api/v1/networks/merge-preview", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		srcID := q.ID("source_network_id")
		dstID := q.ID("target_network_id")
		if srcID <= 0 {
			q.Invalid("source_network_id")
		}
		if dstID <= 0 {
			q.Invalid("target_network_id")
		}
		if q.Fail(w) {
			return
		}
		preview, err := d.Assets.PreviewMergeNetworks(r.Context(), srcID, dstID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if len(preview.SourceHostIDs) > 0 {
			n, err := d.Resources.CountByHostIDs(r.Context(), preview.SourceHostIDs)
			if err != nil {
				httpx.Internal(w, err)
				return
			}
			preview.ResourcesRebound = n
		}
		httpx.OK(w, preview)
	})

	mux.HandleFunc("POST /api/v1/networks/merge", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			SourceNetworkID int64 `json:"source_network_id"`
			TargetNetworkID int64 `json:"target_network_id"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Assets.MergeNetworks(r.Context(), operator(r), in.SourceNetworkID, in.TargetNetworkID, 0)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, res.Network)
	})

	mux.HandleFunc("DELETE /api/v1/networks/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Assets.DeleteNetwork(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})
}

func probeViews(w http.ResponseWriter, r *http.Request, d Deps, items []probe.Probe) ([]wiring.ProbeView, bool) {
	views, err := d.ProbeViews(r.Context(), items)
	if err != nil {
		httpx.Internal(w, err)
		return nil, false
	}
	return views, true
}

func mountProbes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/probes", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		orgID := q.ID("organization_id")
		resourceID := q.ID("resource_id")
		if q.Fail(w) {
			return
		}
		page, err := d.Probes.List(r.Context(), probe.Filter{
			OrganizationID: orgID,
			ResourceID:     resourceID,
			ResourceKind:   q.Get("resource_kind"),
			Status:         q.Get("status"),
			Query:          q.Get("q"),
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if views, ok := probeViews(w, r, d, page.Items); ok {
			httpx.OK(w, httpx.Page[wiring.ProbeView]{Items: views, Total: page.Total})
		}
	})

	mux.HandleFunc("GET /api/v1/probes/preview", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		resourceID := q.ID("resource_id")
		bridgeID := q.ID("bridge_id")
		if resourceID <= 0 {
			q.Invalid("resource_id")
		}
		if q.Fail(w) {
			return
		}
		plan, err := d.Bridges.PlanResource(r.Context(), resourceID, bridgeID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, plan)
	})

	mux.HandleFunc("POST /api/v1/probes", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ResourceID int64  `json:"resource_id"`
			BridgeID   int64  `json:"bridge_id"`
			Remark     string `json:"remark"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		p, plan, err := d.Probes.Trigger(r.Context(), operator(r), probe.TriggerInput{ResourceID: in.ResourceID, BridgeID: in.BridgeID, Remark: in.Remark})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if views, ok := probeViews(w, r, d, []probe.Probe{p}); ok {
			httpx.Created(w, map[string]any{"probe": views[0], "route": plan})
		}
	})

	mux.HandleFunc("GET /api/v1/probes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		p, err := d.Probes.Get(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if views, ok := probeViews(w, r, d, []probe.Probe{p}); ok {
			httpx.OK(w, views[0])
		}
	})

	mux.HandleFunc("POST /api/v1/probes/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if r.ContentLength != 0 && !httpx.DecodeStrict(w, r, &struct{}{}) {
			return
		}
		p, err := d.Probes.Cancel(r.Context(), operator(r), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		if views, ok := probeViews(w, r, d, []probe.Probe{p}); ok {
			httpx.OK(w, views[0])
		}
	})

	// ---- 探针规则 (Probe Rules) ----

	mux.HandleFunc("GET /api/v1/probe-rules", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		f := probe.RuleFilter{
			Name:     q.Get("name"),
			Kind:     q.Get("kind"),
			Category: q.Get("category"),
			Limit:    limit,
			Offset:   offset,
			Sort:     q.Get("sort"),
		}
		if es := q.Get("enabled"); es != "" {
			enabled := es == "true" || es == "1"
			f.Enabled = &enabled
		}
		page, err := d.Probes.ListRules(r.Context(), f)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/probe-rules", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Key         string          `json:"key"`
			Name        string          `json:"name"`
			Kind        string          `json:"kind"`
			Category    string          `json:"category"`
			Pattern     string          `json:"pattern"`
			Spec        json.RawMessage `json:"spec"`
			Description string          `json:"description"`
			Enabled     *bool           `json:"enabled"`
			Remark      string          `json:"remark"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Probes.CreateRule(r.Context(), operator(r), probe.Rule{
			Key:         in.Key,
			Name:        in.Name,
			Kind:        in.Kind,
			Category:    in.Category,
			Pattern:     in.Pattern,
			Spec:        in.Spec,
			Description: in.Description,
			Enabled:     in.Enabled == nil || *in.Enabled,
			Remark:      in.Remark,
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.Created(w, item)
	})

	mux.HandleFunc("GET /api/v1/probe-rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Probes.GetRule(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("PUT /api/v1/probe-rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in probe.RuleUpdate
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Probes.UpdateRule(r.Context(), operator(r), id, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("DELETE /api/v1/probe-rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Probes.DeleteRule(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	// ---- 探针配置 (全局默认 + 组织沿用/自定义) ----

	mux.HandleFunc("GET /api/v1/probe-settings", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := d.Probes.GetGlobalSettings(r.Context())
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, cfg)
	})

	mux.HandleFunc("PUT /api/v1/probe-settings", func(w http.ResponseWriter, r *http.Request) {
		var in probe.SettingsInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		cfg, err := d.Probes.SaveSettings(r.Context(), operator(r), 0, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, cfg)
	})

	mux.HandleFunc("GET /api/v1/organizations/{id}/probe-settings", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if _, err := d.Organizations.Get(r.Context(), orgID); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		view, err := d.Probes.GetOrganizationSettings(r.Context(), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})

	mux.HandleFunc("PUT /api/v1/organizations/{id}/probe-settings", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in probe.SettingsInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if _, err := d.Probes.SaveSettings(r.Context(), operator(r), orgID, in); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		view, err := d.Probes.GetOrganizationSettings(r.Context(), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})

	mux.HandleFunc("DELETE /api/v1/organizations/{id}/probe-settings", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		view, err := d.Probes.ResetSettings(r.Context(), operator(r), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})
}
