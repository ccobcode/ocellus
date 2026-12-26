package router

import (
	"net/http"
	"strings"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/internal/expkit"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type expkitValidateResponse struct {
	expkit.DraftValidation
	MatchedAssets *int `json:"matched_assets,omitempty"`
}

func mountExpkit(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/expkit/rules", func(w http.ResponseWriter, r *http.Request) {
		page, err := d.Expkit.List(r.Context(), httpx.Query(r).Get("q"))
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("GET /api/v1/expkit/intakes", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		f := expkit.IntakeFilter{Status: q.Get("status"), Query: q.Get("q"), Limit: limit, Offset: offset}
		if q.Fail(w) {
			return
		}
		page, err := d.Expkit.ListIntakes(r.Context(), f)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		views, err := d.ExpkitIntakeViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.ExpkitIntakeView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("GET /api/v1/expkit/intakes/counts", func(w http.ResponseWriter, r *http.Request) {
		counts, err := d.Expkit.IntakeCounts(r.Context(), httpx.Query(r).Get("q"))
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.OK(w, counts)
	})

	mux.HandleFunc("POST /api/v1/expkit/intakes", func(w http.ResponseWriter, r *http.Request) {
		var in expkit.CreateIntakeInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		intake, err := d.Expkit.CreateIntake(r.Context(), operator(r), 0, in)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		writeExpkitIntake(w, r, d, intake, http.StatusCreated)
	})

	mux.HandleFunc("GET /api/v1/expkit/intakes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		intake, err := d.Expkit.GetIntake(r.Context(), id)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		writeExpkitIntake(w, r, d, intake, http.StatusOK)
	})

	mux.HandleFunc("POST /api/v1/expkit/intakes/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		note, ok := decodeOptionalNote(w, r)
		if !ok {
			return
		}
		intake, err := d.Expkit.Approve(r.Context(), operator(r), id, note)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		writeExpkitIntake(w, r, d, intake, http.StatusOK)
	})

	mux.HandleFunc("POST /api/v1/expkit/intakes/{id}/reject", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		note, ok := decodeOptionalNote(w, r)
		if !ok {
			return
		}
		intake, err := d.Expkit.Reject(r.Context(), operator(r), id, note)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		writeExpkitIntake(w, r, d, intake, http.StatusOK)
	})

	mux.HandleFunc("GET /api/v1/expkit/intakes/{id}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		snap, err := d.Expkit.Snapshot(r.Context(), id)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.OK(w, snap)
	})

	mux.HandleFunc("POST /api/v1/expkit/validate", func(w http.ResponseWriter, r *http.Request) {
		var draft expkit.ExpkitDraft
		if !httpx.DecodeStrict(w, r, &draft) {
			return
		}
		val, err := d.Expkit.ValidateDraft(r.Context(), draft)
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		resp := expkitValidateResponse{DraftValidation: val}
		if strings.TrimSpace(val.Detail.Fingerprint) != "" {
			if page, serr := d.Assets.SearchAssets(r.Context(), asset.AssetFilter{Query: val.Detail.Fingerprint, Limit: 1}); serr == nil {
				n := page.Total
				resp.MatchedAssets = &n
			}
		}
		httpx.OK(w, resp)
	})

	mux.HandleFunc("POST /api/v1/expkit/intakes/{id}/install", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in intakeInstall
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Expkit.Install(r.Context(), operator(r), id, expkit.InstallInput{SHA256: in.SHA256, AllowOverride: in.AllowOverride, Note: strings.TrimSpace(in.Note)})
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.Created(w, res)
	})

	mux.HandleFunc("DELETE /api/v1/expkit/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		restored, err := d.Expkit.DeleteRule(r.Context(), operator(r), r.PathValue("id"))
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]bool{"restored": restored})
	})

	mux.HandleFunc("GET /api/v1/expkit/rules/{id}/source", func(w http.ResponseWriter, r *http.Request) {
		src, err := d.Expkit.ReadSource(r.Context(), r.PathValue("id"))
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.OK(w, src)
	})

	mux.HandleFunc("GET /api/v1/expkit/rules/{id}", func(w http.ResponseWriter, r *http.Request) {
		detail, err := d.Expkit.Get(r.Context(), r.PathValue("id"))
		if err != nil {
			expkitErrors.Fail(w, err)
			return
		}
		httpx.OK(w, detail)
	})
}
