package router

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// 文件名带内容哈希的 assets/ 可以缓存；入口页与其余地址固定的文件每次校验，升级后不会新旧混用。
func TestConsoleFilesAtFixedAddressesAreRevalidated(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"index.html", "assets/index-abc.js", "plugin-runtime/runtime.js"} {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h, err := consoleHandler("", dir)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/":                               "no-cache",
		"/organizations/1/hosts":          "no-cache",
		"/plugin-runtime/runtime.js?v=1a": "no-cache",
		"/assets/gone-abc.js":             "no-cache", // 旧版本的文件已不在，答的是入口页
		"/assets/index-abc.js":            "",
	} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if got := w.Header().Get("Cache-Control"); w.Code != http.StatusOK || got != want {
			t.Errorf("GET %s: %d Cache-Control=%q, want %q", path, w.Code, got, want)
		}
	}
}
