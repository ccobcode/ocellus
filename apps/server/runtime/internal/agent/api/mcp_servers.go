package api

import (
	"context"
	"net/http"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/mcpclient"
)

// connectWait 为保存与重连等待首次连接结果的超时; 超时后先行返回连接中状态.
const connectWait = 15 * time.Second

func (h *Handler) listMCPServers(w http.ResponseWriter, r *http.Request) {
	list, err := h.MCP.Servers(r.Context())
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, list)
}

// saveMCPServer 新增 (POST) 或更新 (PUT) MCP 服务器并触发连接 (env/headers 为 null 保留原值, 空串清空).
func (h *Handler) saveMCPServer(w http.ResponseWriter, r *http.Request) {
	var in mcpclient.Input
	if !httpx.Decode(w, r, &in) {
		return
	}
	var id int64
	if r.PathValue("id") != "" {
		var valid bool
		if id, valid = httpx.PathID(w, r, "id"); !valid {
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), connectWait)
	defer cancel()
	v, err := h.MCP.Save(ctx, id, in)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, v)
}

func (h *Handler) deleteMCPServer(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	if err := h.MCP.Delete(r.Context(), id); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, nil)
}

// reconnectMCPServer 跳过退避立即重连并返回结果.
func (h *Handler) reconnectMCPServer(w http.ResponseWriter, r *http.Request) {
	id, valid := httpx.PathID(w, r, "id")
	if !valid {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), connectWait)
	defer cancel()
	v, err := h.MCP.Reconnect(ctx, id)
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, v)
}
