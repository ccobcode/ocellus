package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ccobcode/ocellus/runtime/httpx"
	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
)

// 引用标签（@{<kind>:<key>}）批量解析入口（见 @docs/internals/console.md#引用标签）：覆盖 workspace，session 与插件种类，文件标签不经此处。

// RefEntry 为解析后的引用展示项；Meta 透传插件返回的扩展数据。
type RefEntry struct {
	Label string `json:"label"`
	Hint  string `json:"hint,omitempty"`
	Meta  any    `json:"meta,omitempty"`
}

const (
	maxRefs         = 100         // 单次解析引用数上限
	pageRefsTimeout = time.Second // 单页消息随附引用解析超时，超时项留待前端按需请求
)

// refToken 匹配 @{<kind>:<key>}（同 harness/mentions.go）。
var refToken = regexp.MustCompile(`@\{([a-z][a-z0-9-]*(?:/[a-z][a-z0-9-]*)?):([^{}\n]+)\}`)

// splitRef 拆分并校验 "<kind>:<key>"。
func splitRef(ref string) (kind, key string, valid bool) {
	m := refToken.FindStringSubmatch("@{" + ref + "}")
	if m == nil || m[0] != "@{"+ref+"}" {
		return "", "", false
	}
	return m[1], m[2], true
}

// resolveRefs 并发按种类解析引用：命中返回条目，不存在或插件停用返回 nil，超时或错误省略（由前端按需重试）；插件种类要求 workspaceID 非零。
func (h *Handler) resolveRefs(ctx context.Context, workspaceID int64, refs []string) map[string]*RefEntry {
	if len(refs) == 0 {
		return map[string]*RefEntry{}
	}
	byKind := map[string][]string{}
	var kinds []string
	for _, ref := range refs {
		kind, key, valid := splitRef(ref)
		if !valid {
			continue
		}
		if _, seen := byKind[kind]; !seen {
			kinds = append(kinds, kind)
		}
		byKind[kind] = append(byKind[kind], key)
	}
	out := map[string]*RefEntry{}
	var mu sync.Mutex
	put := func(kind, key string, e *RefEntry) {
		mu.Lock()
		defer mu.Unlock()
		out[kind+":"+key] = e
	}
	var wg sync.WaitGroup
	for _, kind := range kinds {
		wg.Go(func() {
			h.resolveKind(ctx, workspaceID, kind, byKind[kind], func(key string, e *RefEntry) { put(kind, key, e) })
		})
	}
	wg.Wait()
	return out
}

func (h *Handler) resolveKind(ctx context.Context, workspaceID int64, kind string, keys []string, put func(key string, e *RefEntry)) {
	if workspaceID == 0 && strings.Contains(kind, "/") {
		return
	}
	switch kind {
	case "workspace":
		resolveIDs(ctx, keys, put, func(id int64) (*RefEntry, error) {
			ws, err := h.LookupWorkspace(ctx, id)
			if err != nil || !ws.Exists {
				return nil, err
			}
			return &RefEntry{Label: ws.Name}, nil
		})
	case "session":
		h.resolveSessions(ctx, keys, put)
	default:
		if !strings.Contains(kind, "/") {
			return // 忽略文件等宿主前端自解析种类
		}
		k, registered := h.Catalog.Mention(kind)
		var entries map[string]*contrib.MentionEntry
		if registered {
			var err error
			if entries, err = k.Resolve(ctx, workspaceID, keys); err != nil {
				return
			}
		}
		for _, key := range keys {
			if e := entries[key]; e != nil {
				put(key, &RefEntry{Label: e.Label, Hint: e.Hint, Meta: e.Meta})
			} else {
				put(key, nil)
			}
		}
	}
}

// resolveIDs 按正整数 id 解析宿主条目（非正整数或未命中记 nil，读取失败跳过）。
func resolveIDs(ctx context.Context, keys []string, put func(key string, e *RefEntry), read func(id int64) (*RefEntry, error)) {
	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}
		id, err := strconv.ParseInt(key, 10, 64)
		if err != nil || id <= 0 {
			put(key, nil)
			continue
		}
		e, err := read(id)
		if err != nil {
			continue
		}
		put(key, e)
	}
}

// resolveSessions 一次查询解析全部会话标题（含回收站；未命名会话的标题为空串），读取失败时整批跳过。
func (h *Handler) resolveSessions(ctx context.Context, keys []string, put func(key string, e *RefEntry)) {
	ids := make([]int64, 0, len(keys))
	for _, key := range keys {
		if id, err := strconv.ParseInt(key, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	found, err := h.Harness.SessionsByID(ctx, ids)
	if err != nil {
		return
	}
	for _, key := range keys {
		id, _ := strconv.ParseInt(key, 10, 64)
		if s := found[id]; s != nil {
			put(key, &RefEntry{Label: s.Title})
		} else {
			put(key, nil)
		}
	}
}

// refs 处理 GET /refs 批量引用解析；省略 workspace 时跳过插件种类，仅解析 workspace 与 session 种类。
func (h *Handler) refs(w http.ResponseWriter, r *http.Request) {
	q := httpx.Query(r)
	workspaceID := q.Int("workspace", 0)
	if q.Fail(w) {
		return
	}
	if workspaceID != 0 {
		ws, err := h.LookupWorkspace(r.Context(), int64(workspaceID))
		if err != nil {
			apiErrors.Fail(w, err)
			return
		}
		if !ws.Exists || workspaceID < 0 {
			httpx.Fail(w, http.StatusNotFound, "workspace.notFound", fmt.Sprintf("workspace %d does not exist", workspaceID), map[string]any{"id": workspaceID})
			return
		}
	}
	var refs []string
	for _, ref := range r.URL.Query()["ref"] {
		if _, _, valid := splitRef(ref); !valid {
			httpx.Fail(w, http.StatusBadRequest, "request.badParam", fmt.Sprintf("invalid ref: %q", ref), map[string]any{"name": "ref", "value": ref})
			return
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 || len(refs) > maxRefs {
		httpx.Fail(w, http.StatusBadRequest, "request.badParam", fmt.Sprintf("give 1 to %d refs", maxRefs), map[string]any{"name": "ref", "value": len(refs)})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), mentionCallTimeout)
	defer cancel()
	httpx.OK(w, map[string]any{"refs": h.resolveRefs(ctx, int64(workspaceID), refs)})
}

// pageRefs 按出现顺序提取一页消息中的去重引用（至多 maxRefs 条）。
func pageRefs(msgs []session.Message) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range msgs {
		var parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(m.Parts, &parts) != nil {
			continue
		}
		for _, p := range parts {
			if p.Type != "text" {
				continue
			}
			for _, sm := range refToken.FindAllStringSubmatch(p.Text, -1) {
				ref := sm[1] + ":" + sm[2]
				if seen[ref] || len(out) >= maxRefs {
					continue
				}
				seen[ref] = true
				out = append(out, ref)
			}
		}
	}
	return out
}
