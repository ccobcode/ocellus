package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

type settingsView struct {
	Settings config.Settings `json:"settings"`
	Defaults config.Settings `json:"defaults"`
}

func (h *Handler) getSettings(w http.ResponseWriter, _ *http.Request) {
	cur, def := h.Config.Settings()
	httpx.OK(w, settingsView{Settings: cur, Defaults: def})
}

// dockerImages 列出指定或已保存 Docker socket 的本地镜像 (不可达返回 502).
func (h *Handler) dockerImages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Socket *string `json:"socket"`
	}
	if !httpx.DecodeLimit(w, r, &in, 16<<10) {
		return
	}
	s, _ := h.Config.Settings()
	socket := s.Sandbox.DockerSocket
	if in.Socket != nil {
		socket = *in.Socket
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	images, err := sandbox.DockerImages(ctx, socket)
	if err != nil {
		httpx.Fail(w, http.StatusBadGateway, "docker.unreachable", err.Error(), map[string]any{"error": err.Error()})
		return
	}
	httpx.OK(w, images)
}

// patchSettings 在锁内将部分 JSON 合并至运行设置副本并校验落库, 失败不生效.
func (h *Handler) patchSettings(w http.ResponseWriter, r *http.Request) {
	var body json.RawMessage
	if !httpx.Decode(w, r, &body) {
		return
	}
	err := h.Config.UpdateSettings(r.Context(), func(s *config.Settings) error {
		if err := json.Unmarshal(body, s); err != nil {
			return fmt.Errorf("%w: %v", config.ErrInvalidSettings, err)
		}
		return nil
	})
	if err != nil {
		apiErrors.Fail(w, err)
		return
	}
	h.getSettings(w, r)
}

func (h *Handler) getPreferences(w http.ResponseWriter, r *http.Request) {
	p, err := h.Config.Preferences(r.Context())
	if err != nil {
		httpx.Internal(w, err)
		return
	}
	httpx.OK(w, p)
}

// setReplyLanguage 保存模型回复语言偏好 (en | zh-CN), 下一轮生效.
func (h *Handler) setReplyLanguage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ReplyLanguage string `json:"reply_language"`
	}
	if !httpx.DecodeLimit(w, r, &in, 1<<10) {
		return
	}
	lang := strings.TrimSpace(in.ReplyLanguage)
	if err := h.Config.SetReplyLanguage(r.Context(), lang); err != nil {
		apiErrors.Fail(w, err)
		return
	}
	httpx.OK(w, map[string]string{"reply_language": lang})
}
