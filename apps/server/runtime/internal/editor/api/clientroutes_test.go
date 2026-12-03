package api

import (
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/clientscan"
)

// 控制台 (apps/web/src) 里每一处对 /api/v1/editor 的调用都要落在 Routes() 的路由表上, 连同方法.
// 路由表来自真实的 Routes() (只查路由, 不执行处理器); Core 一侧的同名测试 (internal/router) 核对挂载点.
func TestClientCallsResolveToEditorRoutes(t *testing.T) {
	calls, err := clientscan.Scan(filepath.Join("..", "..", "..", "..", "..", "web", "src"))
	if err != nil {
		t.Fatal(err)
	}
	mux, ok := (&Handler{}).Routes().(*http.ServeMux)
	if !ok {
		t.Fatal("Routes() 返回的不是 *http.ServeMux: 本测试要借它的路由表核对前端调用")
	}
	count := 0
	for _, c := range calls {
		if !strings.HasPrefix(c.Path, "/api/v1/editor/") {
			continue
		}
		count++
		if !clientscan.Routed(mux, c, "/api/v1/editor") {
			t.Errorf("%s: editor 的路由表里没有这条路由 (路径或方法不对)", c)
		}
	}
	if count < 20 {
		t.Fatalf("只核对了 %d 处对 editor 接口的调用: 扫描根或识别变了", count)
	}
}
