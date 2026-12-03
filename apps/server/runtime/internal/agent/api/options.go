package api

import (
	"slices"
	"strings"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// maxOptions 为下拉检索接口的 limit 上限.
const maxOptions = 200

type optionFilter struct {
	text  string
	limit int
}

// parseOptionFilter 解析 q 与 limit (超限记入 q 返回 400).
func parseOptionFilter(q *httpx.Params) optionFilter {
	f := optionFilter{text: strings.ToLower(strings.TrimSpace(q.Get("q"))), limit: q.Int("limit", 0)}
	if f.limit > maxOptions {
		q.Invalid("limit")
	}
	return f
}

// filterOptions 按不区分大小写的子串与数量上限过滤 items (保持原序).
func filterOptions[T any](items []T, f optionFilter, fields func(T) []string) []T {
	if f.text == "" && f.limit == 0 {
		return items
	}
	out := make([]T, 0, len(items))
	for _, it := range items {
		if f.limit > 0 && len(out) == f.limit {
			break
		}
		if f.text == "" || slices.ContainsFunc(fields(it), func(s string) bool { return strings.Contains(strings.ToLower(s), f.text) }) {
			out = append(out, it)
		}
	}
	return out
}
