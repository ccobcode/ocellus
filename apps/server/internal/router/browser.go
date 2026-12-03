package router

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/ccobcode/ocellus/internal/browser"
	"github.com/ccobcode/ocellus/internal/journal"
	"github.com/ccobcode/ocellus/internal/wiring"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

var browserErrors = httpx.Errors{
	{Err: browser.ErrBridgeInvalid, Status: http.StatusBadRequest, Key: "browser.bridgeInvalid", Detail: true},
	{Err: browser.ErrInvalid, Status: http.StatusBadRequest},
	{Err: browser.ErrNotFound, Status: http.StatusNotFound},
	{Err: browser.ErrConflict, Status: http.StatusConflict, Key: "browser.conflict", Detail: true},
	{Err: browser.ErrTakeover, Status: http.StatusConflict, Key: "browser.takeover", Detail: true},
	{Err: browser.ErrTargetBlocked, Status: http.StatusForbidden, Key: "browser.targetBlocked", Detail: true},
	{Err: browser.ErrTokenRejected, Status: http.StatusBadGateway, Key: "browser.tokenRejected"},
	{Err: browser.ErrBusy, Status: http.StatusServiceUnavailable, Key: "browser.busy"},
	{Err: browser.ErrUnavailable, Status: http.StatusServiceUnavailable, Key: "browser.unavailable"},
}

func browserSession(w http.ResponseWriter, r *http.Request, d Deps) (org, id int64, ok bool) {
	if id, ok = httpx.PathID(w, r, "id"); !ok {
		return 0, 0, false
	}
	org, err := d.Browser.OrganizationOf(r.Context(), id)
	if err != nil {
		browserErrors.Fail(w, err)
		return 0, 0, false
	}
	return org, id, true
}

func mountBrowser(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/browser-sessions", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		orgID := q.ID("organization_id")
		limit, offset := q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		page, err := d.Browser.List(r.Context(), browser.Filter{
			OrganizationID: orgID,
			Origin:         q.Get("origin"),
			Status:         q.Get("status"),
			Query:          q.Get("q"),
			Limit:          limit,
			Offset:         offset,
		})
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		views, err := d.BrowserSessionViews(r.Context(), page.Items)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, httpx.Page[wiring.BrowserSessionView]{Items: views, Total: page.Total})
	})

	mux.HandleFunc("POST /api/v1/browser-sessions", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			OrganizationID int64                  `json:"organization_id"`
			Origin         string                 `json:"origin"`
			Name           string                 `json:"name"`
			Bridge         string                 `json:"bridge"`
			ContextOptions browser.ContextOptions `json:"context_options"`
			TTLSec         int                    `json:"ttl_sec"`
			Remark         string                 `json:"remark"`
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		sess, err := d.Browser.Open(r.Context(), operator(r), in.OrganizationID, browser.OpenInput{
			Origin:         in.Origin,
			Name:           in.Name,
			Bridge:         in.Bridge,
			ContextOptions: in.ContextOptions,
			TTLSec:         in.TTLSec,
			Remark:         in.Remark,
		})
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		writeBrowserSession(w, r, d, sess, http.StatusCreated)
	})

	mux.HandleFunc("GET /api/v1/browser-sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		org, id, ok := browserSession(w, r, d)
		if !ok {
			return
		}
		sess, err := d.Browser.Get(r.Context(), org, id)
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		writeBrowserSession(w, r, d, sess, http.StatusOK)
	})

	mux.HandleFunc("GET /api/v1/browser-sessions/{id}/screen", func(w http.ResponseWriter, r *http.Request) {
		org, id, ok := browserSession(w, r, d)
		if !ok {
			return
		}
		q := httpx.Query(r)
		quality := q.Int("quality", 75)
		tabID := q.Get("tab_id")
		if q.Fail(w) {
			return
		}
		frame, err := d.Browser.Screen(r.Context(), operator(r), org, id, quality, tabID)
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		httpx.OK(w, frame)
	})

	// 实时画面 SSE (需持有接管租约): 每帧 {"kind":"frame","frame":{...}}, 结束时 {"kind":"end","reason":"session_inactive"|"lease_ended"|"stream_closed"}.
	mux.HandleFunc("GET /api/v1/browser-sessions/{id}/screen/stream", func(w http.ResponseWriter, r *http.Request) {
		org, id, ok := browserSession(w, r, d)
		if !ok {
			return
		}
		q := httpx.Query(r)
		quality := q.Int("quality", 70)
		if q.Fail(w) {
			return
		}
		events, err := d.Browser.StreamScreen(r.Context(), operator(r), org, id, quality)
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		httpx.SSE(w, r, events, d.Closing, func(w io.Writer, ev browser.ScreenEvent) {
			if ev.End != "" {
				_, _ = fmt.Fprintf(w, "data: {\"kind\":\"end\",\"reason\":%q}\n\n", ev.End)
				return
			}
			_, _ = io.WriteString(w, `data: {"kind":"frame","frame":`)
			_, _ = w.Write(ev.Frame)
			_, _ = io.WriteString(w, "}\n\n")
		})
	})

	mux.HandleFunc("POST /api/v1/browser-sessions/{id}/input", func(w http.ResponseWriter, r *http.Request) {
		org, id, ok := browserSession(w, r, d)
		if !ok {
			return
		}
		var in browser.TakeoverInput
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		frame, err := d.Browser.Input(r.Context(), operator(r), org, id, in)
		if err != nil {
			browserErrors.Fail(w, err)
			return
		}
		httpx.OK(w, frame)
	})

	sessionAction := func(act func(ctx context.Context, actor journal.Actor, org, id int64) (browser.Session, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			org, id, ok := browserSession(w, r, d)
			if !ok {
				return
			}
			if r.ContentLength != 0 && !httpx.DecodeStrict(w, r, &struct{}{}) {
				return
			}
			sess, err := act(r.Context(), operator(r), org, id)
			if err != nil {
				browserErrors.Fail(w, err)
				return
			}
			writeBrowserSession(w, r, d, sess, http.StatusOK)
		}
	}
	mux.HandleFunc("POST /api/v1/browser-sessions/{id}/hibernate", sessionAction(d.Browser.Hibernate))
	mux.HandleFunc("POST /api/v1/browser-sessions/{id}/close", sessionAction(d.Browser.Close))
	mux.HandleFunc("POST /api/v1/browser-sessions/{id}/lease", sessionAction(d.Browser.AcquireLease))
	mux.HandleFunc("DELETE /api/v1/browser-sessions/{id}/lease", sessionAction(d.Browser.ReleaseLease))
}

func writeBrowserSession(w http.ResponseWriter, r *http.Request, d Deps, sess browser.Session, status int) {
	views, err := d.BrowserSessionViews(r.Context(), []browser.Session{sess})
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
