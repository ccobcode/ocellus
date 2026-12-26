package router

import (
	"net/http"

	"github.com/ccobcode/ocellus/internal/notification"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

func mountNotifications(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("GET /api/v1/notification-channels", func(w http.ResponseWriter, r *http.Request) {
		q := httpx.Query(r)
		limit, offset := q.Page(50, 200)
		if q.Fail(w) {
			return
		}
		page, err := d.Notifications.List(r.Context(), limit, offset)
		if err != nil {
			httpx.Internal(w, err)
			return
		}
		httpx.OK(w, page)
	})

	mux.HandleFunc("POST /api/v1/notification-channels", func(w http.ResponseWriter, r *http.Request) {
		var in notification.Input
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Notifications.Create(r.Context(), operator(r), in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.Created(w, item)
	})

	mux.HandleFunc("PUT /api/v1/notification-channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		var in notification.Input
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		item, err := d.Notifications.Update(r.Context(), operator(r), id, in)
		if err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, item)
	})

	mux.HandleFunc("DELETE /api/v1/notification-channels/{id}", func(w http.ResponseWriter, r *http.Request) {
		id, ok := httpx.PathID(w, r, "id")
		if !ok {
			return
		}
		if err := d.Notifications.Delete(r.Context(), operator(r), id); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "deleted"})
	})

	// 按表单发送测试消息；id 为已有渠道时，凭据留空沿用已存的。
	mux.HandleFunc("POST /api/v1/notification-channels/test", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			ID int64 `json:"id"`
			notification.Input
		}
		if !httpx.DecodeStrict(w, r, &in) {
			return
		}
		if err := d.Notifications.Test(r.Context(), in.ID, in.Input); err != nil {
			ownStatus.Fail(w, err)
			return
		}
		httpx.OK(w, map[string]string{"status": "sent"})
	})
}
