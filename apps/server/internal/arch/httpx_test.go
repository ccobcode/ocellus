package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Ocellus REST 接口的 JSON 响应一律经 runtime/httpx 写出 ({code, message, key, args, data}, code 等于 HTTP 状态码).
func TestJSONResponsesGoThroughHTTPX(t *testing.T) {
	direct := regexp.MustCompile(`json\.NewEncoder\(w\)|"code":\s*http\.Status`)
	root := filepath.Join("..", "..")
	var files int
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			files++
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if direct.Match(b) {
				t.Errorf("%s: JSON responses must go through runtime/httpx", rel)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 15 {
		t.Fatalf("only scanned %d Go files; check scan root", files)
	}
}
