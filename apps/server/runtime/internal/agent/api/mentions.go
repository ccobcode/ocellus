package api

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
)

const (
	defaultMentionLimit = 8
	maxMentionLimit     = 50
	mentionCallTimeout  = 10 * time.Second // 插件检索与解析调用超时
)

type pluginMentionKind struct {
	Plugin  string `json:"plugin"`
	Kind    string `json:"kind"`
	Label   string `json:"label"`
	View    string `json:"view,omitempty"`
	Pattern string `json:"pattern,omitempty"`
}

// listMentionKinds 返回插件登记的 @ 引用种类.
func (h *Handler) listMentionKinds(w http.ResponseWriter, r *http.Request) {
	locale := contrib.RequestLocale(r)
	out := []pluginMentionKind{}
	for _, k := range h.Catalog.Mentions() {
		out = append(out, pluginMentionKind{Plugin: k.Plugin, Kind: k.Kind, Label: k.Label.In(locale), View: k.View, Pattern: k.Pattern})
	}
	httpx.OK(w, out)
}

// searchMentions 代理调用插件搜索工作空间内可引用条目, 过滤非法引用键.
func (h *Handler) searchMentions(w http.ResponseWriter, r *http.Request) {
	workspaceID, good := h.workspaceID(w, r)
	if !good {
		return
	}
	k, good := h.mentionKind(w, r)
	if !good {
		return
	}
	q := httpx.Query(r)
	limit, _ := q.Page(defaultMentionLimit, maxMentionLimit)
	if q.Fail(w) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mentionCallTimeout)
	defer cancel()
	items, err := k.Search(ctx, workspaceID, strings.TrimSpace(q.Get("q")), limit)
	if err != nil {
		httpx.Fail(w, http.StatusBadGateway, "mention.searchFailed", fmt.Sprintf("plugin %s failed to search: %v", k.Plugin, err), map[string]any{"plugin": k.Plugin})
		return
	}
	out := make([]contrib.MentionItem, 0, len(items))
	for _, it := range items {
		if validMentionKey(it.Key) && len(out) < limit {
			out = append(out, it)
		}
	}
	httpx.OK(w, out)
}

// mentionKind 按查询参数 kind 查找插件引用种类 (未注册返回 404).
func (h *Handler) mentionKind(w http.ResponseWriter, r *http.Request) (contrib.MentionKind, bool) {
	kind := r.URL.Query().Get("kind")
	if k, found := h.Catalog.Mention(kind); found {
		return k, true
	}
	httpx.Fail(w, http.StatusNotFound, "mention.unknownKind", fmt.Sprintf("no plugin registers the mention kind %q", kind), map[string]any{"kind": kind})
	return contrib.MentionKind{}, false
}

// validMentionKey 校验 key 可嵌入 @{kind:key} (非空且不含花括号与换行).
func validMentionKey(key string) bool {
	return strings.TrimSpace(key) != "" && !strings.ContainsAny(key, "{}\n")
}
