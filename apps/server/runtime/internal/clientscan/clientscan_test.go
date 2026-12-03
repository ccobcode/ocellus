package clientscan

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

// 调用的形状: 注释, JSX 属性, startsWith 的前缀, AGENT 的定义不算; 方法按所在的调用认; 常量展开; 查询串与后缀丢弃.
func TestScanSource(t *testing.T) {
	const src = "" +
		"// GET /api/v1/commented/out\n" +
		" * POST /api/v1/block/comment\n" +
		"const AGENT = \"/api/v1/agent\";\n" +
		"const base = `/api/v1/agent/workspaces/${workspaceID}/goals`;\n" +
		"const a = useList<Workspace>(`/api/v1/workspaces${qs ? `?${qs}` : \"\"}`);\n" +
		"const b = useFetch<{ n: number }>(ok ? `/api/v1/stats` : null);\n" +
		"await saveRow<Fact>(\n  `/api/v1/facts/${editing.id}`, \"PUT\", body, \"事实\");\n" +
		"await saveRow<G>(`${base}/${id}`, \"PATCH\", {});\n" +
		"await deleteRow(`/api/v1/workspaces/${p.id}/assets/${k}/${i}`, \"x\");\n" +
		"await fetch(`${AGENT}/files?path=${encodeURIComponent(p)}`, { method: \"DELETE\", headers: h });\n" +
		"await fetch(`${AGENT}/upload`, { headers: h });\n" +
		"const path = editing ? `/api/v1/tasks/${editing.id}` : \"/api/v1/tasks\";\n" +
		"if (!path.startsWith(\"/api/v1/auth/\")) {}\n" +
		"<input placeholder=\"/api/v1/items\" />\n" +
		"pluginSend(`${AGENT}/plugins/${encodeURIComponent(id)}`, { method: \"DELETE\" });\n"
	var got []string
	for _, c := range ScanSource("x.tsx", src) {
		got = append(got, c.Method+" "+c.Path)
	}
	want := []string{
		"GET /api/v1/workspaces",
		"GET /api/v1/stats",
		"PUT /api/v1/facts/{}",
		"PATCH /api/v1/agent/workspaces/{}/goals/{}",
		"DELETE /api/v1/workspaces/{}/assets/{}/{}",
		"DELETE /api/v1/agent/files",
		"GET /api/v1/agent/upload",
		" /api/v1/tasks/{}",
		" /api/v1/tasks",
		"DELETE /api/v1/agent/plugins/{}",
	}
	// base 的定义行本身也是一处 (方法不明) 路径.
	want = append([]string{" /api/v1/agent/workspaces/{}/goals"}, want...)
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("识别结果不对:\n got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// 文档常量 (名字以 DOC 结尾的模板字符串, 带转义的反引号) 里写到的接口不是调用; 后面的调用照常识别, 行号不变.
func TestScanSkipsDocConstants(t *testing.T) {
	const src = "" +
		"const DEV_DOC = `# 写一个插件\n" +
		"调 \\`POST /api/v1/agent/plugins/reassemble\\` 换整套, 产物在 \\`${AGENT}/plugins/x/assets/index.js\\`.\n" +
		"`;\n" +
		"const other = `/api/v1/agent/roles`;\n" +
		"await fetch(`${AGENT}/plugins/install`, { method: \"POST\", body: file });\n"
	var got []string
	for _, c := range ScanSource("x.tsx", src) {
		got = append(got, fmt.Sprintf("%d %s %s", c.Line, c.Method, c.Path))
	}
	want := []string{"4  /api/v1/agent/roles", "5 POST /api/v1/agent/plugins/install"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("识别结果不对:\n got:\n  %s\nwant:\n  %s", strings.Join(got, "\n  "), strings.Join(want, "\n  "))
	}
}

// 真实的 apps/web/src 要扫到足够多的调用, 五种方法都认得出: 扫描根或识别写坏了, 路由测试就是空转.
func TestScanFindsTheConsoleCalls(t *testing.T) {
	calls, err := Scan(filepath.Join("..", "..", "..", "..", "web", "src"))
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) < 100 {
		t.Fatalf("只扫到 %d 处 /api/v1 调用: 扫描根或识别变了, 路由测试没有生效", len(calls))
	}
	byMethod := map[string]int{}
	for _, c := range calls {
		byMethod[c.Method]++
	}
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
		if byMethod[m] == 0 {
			t.Errorf("没有认出一处 %s 调用: %v", m, byMethod)
		}
	}
}
