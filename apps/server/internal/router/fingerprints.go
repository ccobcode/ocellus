package router

import (
	"net/http"
	"strings"

	"github.com/ccobcode/ocellus/internal/asset"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

// intakeInstall 是指纹与 Expkit 录入终审安装请求, sha256 绑定审阅过的表单快照.
type intakeInstall struct {
	SHA256        string `json:"sha256"`
	AllowOverride bool   `json:"allow_override"`
	Note          string `json:"note"`
}

func decodeOptionalNote(w http.ResponseWriter, r *http.Request) (string, bool) {
	if r.Body == nil || r.ContentLength == 0 {
		return "", true
	}
	var in struct {
		Note string `json:"note"`
	}
	if !httpx.DecodeStrict(w, r, &in) {
		return "", false
	}
	return strings.TrimSpace(in.Note), true
}

func mountFingerprints(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/fingerprints", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		f := asset.FingerprintFilter{
			Query:    q.Get("q"),
			Category: q.Get("category"),
			Enabled:  q.OptBool("enabled"),
			Limit:    limit,
			Offset:   offset,
			Sort:     q.Get("sort"),
		}
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.ListFingerprints(r.Context(), f)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/fingerprints", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Name        string `json:"name"`
			Category    string `json:"category"`
			RuleDSL     string `json:"rule_dsl"`
			Description string `json:"description"`
			Enabled     *bool  `json:"enabled"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		fp, err := d.Assets.CreateFingerprint(r.Context(), operator(r), asset.Fingerprint{
			Name:        in.Name,
			Category:    in.Category,
			RuleDSL:     in.RuleDSL,
			Description: in.Description,
			Enabled:     in.Enabled == nil || *in.Enabled,
		})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.Created(w, fp)
	})

	// ---- 指纹规则录入 ----

	mux.HandleFunc("GET /api/v1/fingerprints/intakes", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		f := asset.FingerprintIntakeFilter{Status: q.Get("status"), Query: q.Get("q"), Limit: limit, Offset: offset}
		if q.Fail(w) {
			return
		}
		page, err := d.Assets.ListFingerprintIntakes(r.Context(), f)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("GET /api/v1/fingerprints/intakes/counts", func(w http.ResponseWriter, r *http.Request) {
		counts, err := d.Assets.FingerprintIntakeCounts(r.Context(), httpx.Query(r).Get("q"))
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, counts)
	})

	mux.HandleFunc("POST /api/v1/fingerprints/intakes", func(w http.ResponseWriter, r *http.Request) {
		var in asset.UpsertFingerprintIntakeInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		intake, created, err := d.Assets.UpsertFingerprintIntake(r.Context(), operator(r), in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		upserted(w, created, intake)
	})

	mux.HandleFunc("GET /api/v1/fingerprints/intakes/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		intake, err := d.Assets.GetFingerprintIntake(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, intake)
	})

	mux.HandleFunc("POST /api/v1/fingerprints/intakes/{id}/approve", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		note, ok := decodeOptionalNote(w, r)
		if !ok {
			return
		}
		intake, err := d.Assets.ApproveFingerprintIntake(r.Context(), operator(r), id, note)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, intake)
	})

	mux.HandleFunc("POST /api/v1/fingerprints/intakes/{id}/reject", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		note, ok := decodeOptionalNote(w, r)
		if !ok {
			return
		}
		intake, err := d.Assets.RejectFingerprintIntake(r.Context(), operator(r), id, note)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, intake)
	})

	mux.HandleFunc("GET /api/v1/fingerprints/intakes/{id}/snapshot", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		snap, err := d.Assets.FingerprintIntakeSnapshot(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, snap)
	})

	mux.HandleFunc("POST /api/v1/fingerprints/validate", func(w http.ResponseWriter, r *http.Request) {
		var draft asset.FingerprintDraft
		if !httpx.DecodeStrict(w, r, &draft) {
			return
		}
		val, err := d.Assets.ValidateFingerprintDraft(r.Context(), draft, true)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, val)
	})

	mux.HandleFunc("POST /api/v1/fingerprints/intakes/{id}/install", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in intakeInstall
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		res, err := d.Assets.InstallFingerprintIntake(r.Context(), operator(r), id, asset.FingerprintInstall{SHA256: in.SHA256, AllowOverride: in.AllowOverride, Note: strings.TrimSpace(in.Note)})
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.Created(w, res)
	})

	// ---- 单条指纹规则读写 ----

	mux.HandleFunc("GET /api/v1/fingerprints/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		fp, err := d.Assets.GetFingerprint(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, fp)
	})

	mux.HandleFunc("PUT /api/v1/fingerprints/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in asset.FingerprintPatch
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		fp, err := d.Assets.UpdateFingerprint(r.Context(), operator(r), id, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, fp)
	})

	mux.HandleFunc("DELETE /api/v1/fingerprints/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Assets.DeleteFingerprint(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})
}
