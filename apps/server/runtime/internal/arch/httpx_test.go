package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Ocellus 自己写的 JSON 响应都经 httpx (信封 {code, message, key, args, data}, code 等于 HTTP 状态): 别处不直接把 JSON 编进
// ResponseWriter, 也不手拼带 code 的信封. 纯文本的回答 (入口的拒绝, 桌面登录交接, MCP 协议端点的守卫与探针) 不是 JSON, 不在此列.
func TestJSONResponsesGoThroughHTTPX(t *testing.T) {
	direct := regexp.MustCompile(`json\.NewEncoder\(w\)|"code":\s*http\.Status`)
	root := filepath.Join("..", "..")
	var files int
	for _, top := range []string{"."} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			if strings.HasPrefix(rel, "httpx/") {
				return nil
			}
			files++
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if direct.Match(b) {
				t.Errorf("%s: JSON 响应经 httpx 写 (OK, Status, Fail, Errors.Fail)", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Fatalf("只扫到 %d 个文件: 扫描根或目录布局变了", files)
	}
}
