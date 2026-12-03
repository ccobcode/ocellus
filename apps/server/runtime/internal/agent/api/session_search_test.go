package api

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// 会话搜索: 列表的 q 去掉首尾空白, 至多 200 个字; 摘录截出命中处 (不区分大小写), 前面留一点上文, 截掉的一侧写省略号, 换行压成空格.
func TestSessionSearchQueryAndSnippet(t *testing.T) {
	query := func(q string) *httpx.Params {
		return httpx.Query(httptest.NewRequest("GET", "/sessions?"+url.Values{"q": {q}}.Encode(), nil))
	}
	q := query("  部署 ")
	if f := parseListFilter(q); f.Query != "部署" || q.Fail(httptest.NewRecorder()) {
		t.Fatalf("q 去掉首尾空白: %q", f.Query)
	}
	q = query(strings.Repeat("字", maxQueryRunes+1))
	if parseListFilter(q); !q.Fail(httptest.NewRecorder()) {
		t.Fatal("太长的 q 要 400")
	}

	long := strings.Repeat("前", 50) + "命中Key" + strings.Repeat("后", 200)
	got := snippet(long, "key")
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") || !strings.Contains(got, "命中Key") {
		t.Fatalf("截出命中处, 两侧省略: %q", got)
	}
	if n := utf8.RuneCountInString(strings.Trim(got, "…")); n != 120 {
		t.Fatalf("整段 120 个字: %d", n)
	}
	if got := snippet("第一行\n\n  第二行 key", "KEY"); got != "第一行 第二行 key" {
		t.Fatalf("短的原样, 换行压成空格: %q", got)
	}
}
