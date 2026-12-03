package router

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/organization"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func parseExclusionOrgQuery(q *httpx.Params) int64 {
	raw := strings.TrimSpace(q.Get("organization_id"))
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n < 0 {
		q.Invalid("organization_id")
		return 0
	}
	return n
}

func mountExclusions(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/exclusions", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		orgID := parseExclusionOrgQuery(q)
		var enabled *bool
		if es := strings.TrimSpace(q.Get("enabled")); es != "" {
			switch es {
			case "true", "1":
				v := true
				enabled = &v
			case "false", "0":
				v := false
				enabled = &v
			default:
				q.Invalid("enabled")
			}
		}
		if q.Fail(w) {
			return
		}
		page, err := d.Organizations.ListExclusions(r.Context(), organization.ExclusionFilter{
			OrganizationID: orgID,
			Kind:           q.Get("kind"),
			Category:       q.Get("category"),
			Action:         q.Get("action"),
			Query:          q.Get("q"),
			Enabled:        enabled,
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

	mux.HandleFunc("POST /api/v1/exclusions", func(w http.ResponseWriter, r *http.Request) {
		var in organization.ExclusionInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, _, err := d.Organizations.CreateExclusion(r.Context(), operator(r), in)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.Created(w, item)
	})

	mux.HandleFunc("POST /api/v1/exclusions/batch", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			OrganizationID int64      `json:"organization_id"`
			Text           string     `json:"text"`
			Category       string     `json:"category"`
			Action         string     `json:"action"`
			Reason         string     `json:"reason"`
			ExpiresAt      *time.Time `json:"expires_at"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		items, err := d.Organizations.ImportExclusions(r.Context(), operator(r), organization.ExclusionImport{
			OrganizationID: in.OrganizationID, Lines: in.Text, Category: in.Category, Action: in.Action, Reason: in.Reason, ExpiresAt: in.ExpiresAt,
		})
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		if items == nil {
			items = []organization.ExclusionBatchItem{}
		}
		var created, skipped, failed int
		for _, it := range items {
			switch {
			case it.Error != "":
				failed++
			case it.Created:
				created++
			default:
				skipped++
			}
		}
		httpx.OK(w, map[string]any{
			"items":   items,
			"created": created,
			"skipped": skipped,
			"failed":  failed,
		})
	})

	mux.HandleFunc("POST /api/v1/exclusions/test", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			OrganizationID int64  `json:"organization_id"`
			Target         string `json:"target"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if in.OrganizationID > 0 {
			if _, err := d.Organizations.Get(r.Context(), in.OrganizationID); err != nil {
				organizationErrors.Fail(w, err)
				return
			}
		}
		res, err := d.Organizations.TestExclusion(r.Context(), in.OrganizationID, in.Target)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, res)
	})

	mux.HandleFunc("POST /api/v1/organizations/{id}/exclusions/clone", func(w http.ResponseWriter, r *http.Request) {
		orgID, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		cloned, err := d.Organizations.CloneGlobalExclusions(r.Context(), operator(r), orgID)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]any{"cloned": cloned})
	})

	mux.HandleFunc("GET /api/v1/exclusions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		item, err := d.Organizations.GetExclusion(r.Context(), id)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("PUT /api/v1/exclusions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in organization.ExclusionPatch
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Organizations.UpdateExclusion(r.Context(), operator(r), id, in)
		if err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("DELETE /api/v1/exclusions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if _, err := d.Organizations.DeleteExclusion(r.Context(), operator(r), id); err != nil {
			organizationErrors.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})
}
