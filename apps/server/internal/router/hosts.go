package router

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/survey"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type hostDetailView struct {
	*asset.HostDetail
	Host wiring.HostView `json:"host"`
}

const maxRegisterItems = 500

type hostRegistration struct {
	Target            string           `json:"target"`
	Host              *wiring.HostView `json:"host,omitempty"`
	Survey            *survey.Survey   `json:"survey,omitempty"`
	AlreadyRegistered bool             `json:"already_registered"`
	Warning           string           `json:"warning,omitempty"`
	Error             string           `json:"error,omitempty"`
}

// itemError 将 4xx 错误原样返回单项结果, 其余记日志并返回 "internal error".
func itemError(err error) string {
	var se interface{ HTTPStatus() int }
	if errors.As(err, &se) && se.HTTPStatus() < http.StatusInternalServerError {
		return err.Error()
	}
	if !errors.Is(err, context.Canceled) {
		slog.Error("register host failed", "err", err)
	}
	return "internal error"
}

func registerHosts(w http.ResponseWriter, r *http.Request, d Deps, create bool) {
	var in struct {
		OrganizationID int64                 `json:"organization_id"`
		NetworkID      int64                 `json:"network_id"`
		Items          []survey.RegisterItem `json:"items"`
	}
	if !httpx.DecodeStrict(w, r, &in) {
		return
	}
	switch {
	case in.OrganizationID < 0:
		httpx.Fail(w, http.StatusBadRequest, "", "organization_id cannot be negative", nil)
		return
	case len(in.Items) == 0:
		httpx.Required(w, "items")
		return
	case len(in.Items) > maxRegisterItems:
		httpx.Fail(w, http.StatusBadRequest, "request.tooMany", fmt.Sprintf("items has more than %d entries", maxRegisterItems),
			map[string]any{"name": "items", "max": maxRegisterItems})
		return
	}
	ctx := r.Context()
	if in.OrganizationID > 0 {
		if _, err := d.Organizations.Get(ctx, in.OrganizationID); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
	}
	by := operator(r)
	out := make([]hostRegistration, len(in.Items))
	var rows []asset.HostRow
	var at []int
	for i, item := range in.Items {
		out[i].Target = item.Target
		req := survey.RegisterInput{OrganizationID: in.OrganizationID, NetworkID: in.NetworkID, RegisterItem: item}
		var reg survey.Registration
		var err error
		if create {
			reg, err = d.Surveys.Create(ctx, by, req)
		} else {
			reg, err = d.Surveys.Register(ctx, by, req)
		}
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		row, err := d.Assets.HostRow(ctx, reg.Host.ID, in.OrganizationID)
		if err != nil {
			out[i].Error = itemError(err)
			continue
		}
		out[i].Survey, out[i].AlreadyRegistered, out[i].Warning = reg.Survey, reg.AlreadyRegistered && !create, reg.Warning
		rows, at = append(rows, row), append(at, i)
	}
	views, err := d.HostViews(ctx, in.OrganizationID, rows)
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	for j, i := range at {
		out[i].Host = &views[j]
	}
	httpx.OK(w, map[string]any{"items": out})
}

func mountHosts(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/hosts", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		orgID := q.ID("organization_id")
		networkID := q.ID("network_id")
		ids := q.IDs("ids")
		var asn *int
		if q.Has("asn") {
			asn = new(q.Int("asn", 0))
		}
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.ListHosts(r.Context(), asset.HostFilter{
			Query:          q.Get("q"),
			IDs:            ids,
			NetworkID:      networkID,
			Kind:           q.Get("kind"),
			Source:         q.Get("source"),
			Country:        q.Get("country"),
			ASN:            asn,
			OrganizationID: orgID,
			Apex:           q.Get("apex"),
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		views, err := d.HostViews(r.Context(), orgID, page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.HostView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("POST /api/v1/hosts", func(w http.ResponseWriter, r *http.Request) { registerHosts(w, r, d, false) })

	mux.HandleFunc("GET /api/v1/hosts/derivation", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		if q.Fail(w) {
			return
		}
		out, err := d.Assets.Derivation(r.Context(), orgID)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, out)
	})

	mux.HandleFunc("GET /api/v1/hosts/{host...}", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		if q.Fail(w) {
			return
		}
		detail, err := d.Assets.GetHost(r.Context(), r.PathValue("host"), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		views, err := d.HostViews(r.Context(), orgID, []asset.HostRow{detail.Host})
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, hostDetailView{HostDetail: detail, Host: views[0]})
	})

	mux.HandleFunc("DELETE /api/v1/hosts/{host...}", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		if orgID <= 0 {
			q.Invalid("organization_id")
		}
		if q.Fail(w) {
			return
		}
		res, err := d.Assets.RemoveHost(r.Context(), operator(r), orgID, r.PathValue("host"))
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		keys := make([]string, len(res.Left))
		for i, h := range res.Left {
			keys[i] = h.Key
		}
		httpx.OK(w, map[string]any{"removed": keys})
	})

	mux.HandleFunc("GET /api/v1/assets", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		port := q.Int("port", 0)
		organizationID := q.ID("organization_id")
		networkID := q.ID("network_id")
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.ListAssets(r.Context(), asset.AssetFilter{
			Query:          q.Get("q"),
			Host:           q.Get("host"),
			NetworkID:      networkID,
			Kind:           q.Get("kind"),
			Port:           port,
			Transport:      q.Get("transport"),
			Protocol:       q.Get("protocol"),
			Status:         q.Get("status"),
			OrganizationID: organizationID,
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/assets/register", func(w http.ResponseWriter, r *http.Request) { registerAssets(w, r, d) })

	mux.HandleFunc("POST /api/v1/assets", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			asset.Observation
			OrganizationID int64 `json:"organization_id"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if len(in.Technologies) > 0 {
			httpx.Fail(w, http.StatusBadRequest, "asset.technologiesByRules", "technologies are set by the fingerprint rules", nil)
			return
		}
		var res asset.AssetWriteResult
		var err error
		if in.OrganizationID > 0 {
			res, err = d.Assets.UpsertAsset(r.Context(), operator(r), asset.AssetWrite{OrganizationID: in.OrganizationID, Observation: in.Observation})
		} else {
			res, err = d.Assets.RecordObservation(r.Context(), operator(r), in.Observation)
		}
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		upserted(w, res.Created, res.Asset)
	})

	// organization_id 仅用于决定详情中主机成员信息的组织视角, 不作为过滤条件.
	mux.HandleFunc("GET /api/v1/assets/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		if q.Fail(w) {
			return
		}
		detail, err := d.Assets.GetAsset(r.Context(), id, orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, detail)
	})

	mux.HandleFunc("DELETE /api/v1/assets/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Assets.DeleteAsset(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	mux.HandleFunc("GET /api/v1/surveys", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		organizationID := q.ID("organization_id")
		if q.Fail(w) {
			return
		}
		page, err := d.Surveys.List(r.Context(), survey.Filter{
			Query:          q.Get("q"),
			Status:         q.Get("status"),
			OrganizationID: organizationID,
			Limit:          limit,
			Offset:         offset,
			Sort:           q.Get("sort"),
		})
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/surveys", func(w http.ResponseWriter, r *http.Request) { registerHosts(w, r, d, true) })

	mux.HandleFunc("GET /api/v1/surveys/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		s, err := d.Surveys.Get(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		tasks, err := d.Surveys.Tasks(r.Context(), id)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		views, err := d.TaskViews(r.Context(), tasks)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, map[string]any{"survey": s, "tasks": views})
	})

	mux.HandleFunc("POST /api/v1/surveys/{id}/cancel", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if r.ContentLength != 0 && !httpx.DecodeStrict(w, r, &struct{}{}) {
			return
		}
		s, err := d.Surveys.Cancel(r.Context(), operator(r), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, s)
	})

	// ---- 测绘派生 (全局默认 + 组织沿用/自定义) ----

	mux.HandleFunc("GET /api/v1/survey-derivation", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := d.Surveys.GetGlobalSettings(r.Context())
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, cfg)
	})

	mux.HandleFunc("PUT /api/v1/survey-derivation", func(w http.ResponseWriter, r *http.Request) {
		var in survey.SettingsInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		cfg, err := d.Surveys.SaveSettings(r.Context(), operator(r), 0, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, cfg)
	})

	mux.HandleFunc("GET /api/v1/organizations/{id}/survey-derivation", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if _, err := d.Organizations.Get(r.Context(), orgID); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		view, err := d.Surveys.GetOrganizationSettings(r.Context(), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})

	mux.HandleFunc("PUT /api/v1/organizations/{id}/survey-derivation", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in survey.SettingsInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if _, err := d.Surveys.SaveSettings(r.Context(), operator(r), orgID, in); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		view, err := d.Surveys.GetOrganizationSettings(r.Context(), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})

	mux.HandleFunc("DELETE /api/v1/organizations/{id}/survey-derivation", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		view, err := d.Surveys.ResetSettings(r.Context(), operator(r), orgID)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, view)
	})
}
