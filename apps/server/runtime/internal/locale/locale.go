// Package locale 解析请求界面语言 (en 或 zh-CN, 见 @docs/internals/i18n.md), 规则与 apps/web/src/i18n/locale.ts 一致.
package locale

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
)

const (
	En   = "en"
	ZhCN = "zh-CN"
	// Cookie 保存用户在控制台选择的界面语言.
	Cookie = "ocellus_locale"
	// Header 为路由解析后透传给内部模块与插件的语言头, 会覆盖客户端同名头.
	Header = "X-Ocellus-Locale"
)

func Exact(v string) string {
	if v == En || v == ZhCN {
		return v
	}
	return ""
}

// Chosen 读取 Cookie 中用户选择的语言, 未设置时返回空.
func Chosen(r *http.Request) string {
	c, err := r.Cookie(Cookie)
	if err != nil {
		return ""
	}
	return Exact(c.Value)
}

// FromTag 将语言标签归入 zh-CN 或 en; 空串与 "*" 返回空.
func FromTag(tag string) string {
	t := strings.ToLower(strings.TrimSpace(tag))
	switch {
	case t == "" || t == "*":
		return ""
	case t == "zh" || strings.HasPrefix(t, "zh-") || strings.HasPrefix(t, "zh_"):
		return ZhCN
	}
	return En
}

// Preferred 按 Accept-Language 的 q 值降序稳定返回标签列表, 排除 q=0.
func Preferred(acceptLanguage string) []string {
	type pref struct {
		tag string
		q   float64
	}
	var prefs []pref
	for _, part := range strings.Split(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(part, ";")
		tag = strings.TrimSpace(tag)
		q := 1.0
		for _, p := range strings.Split(params, ";") {
			if k, v, ok := strings.Cut(strings.TrimSpace(p), "="); ok && strings.TrimSpace(k) == "q" {
				if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = f
				}
			}
		}
		if tag != "" && q > 0 {
			prefs = append(prefs, pref{tag, q})
		}
	}
	sort.SliceStable(prefs, func(i, j int) bool { return prefs[i].q > prefs[j].q })
	tags := make([]string, len(prefs))
	for i, p := range prefs {
		tags[i] = p.tag
	}
	return tags
}

// Of 解析请求界面语言: 优先 Cookie, 其次 Accept-Language 首个匹配项, 默认 en.
func Of(r *http.Request) string {
	if c := Chosen(r); c != "" {
		return c
	}
	for _, tag := range Preferred(r.Header.Get("Accept-Language")) {
		if l := FromTag(tag); l != "" {
			return l
		}
	}
	return En
}
