package arch

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 截断文字只有一种写法 (internal/clip.Runes), "调用没执行完" 只有一条模板 (loop.Unfinished): 非测试代码里不另写按字符截断再补标记的写法,
// "did not finish" 只出现在模板里.
func TestOneClipFunctionAndOneUnfinishedTemplate(t *testing.T) {
	// runeClip 认出手写的按字符截断再补标记: string([]rune(s)[:n]) + "…" 或 + "...".
	runeClip := regexp.MustCompile(`\[\]rune\([^)]*\)\[:[^\]]+\]\)\s*\+\s*"(…|\.\.\.)`)
	root := filepath.Join("..", "..")
	var files int
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		files++
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		src := string(b)
		if rel != "internal/clip/clip.go" && runeClip.MatchString(src) {
			t.Errorf("%s: 截断文字用 clip.Runes, 不另写", rel)
		}
		if rel != "internal/agent/loop/text.go" && strings.Contains(src, "did not finish") {
			t.Errorf("%s: 调用没执行完的文案用 loop.Unfinished, 不另写", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if files < 100 {
		t.Fatalf("只扫到 %d 个文件: 扫描根或目录布局变了", files)
	}
}
