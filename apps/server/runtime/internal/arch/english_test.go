package arch

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func hasHan(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return unicode.Is(unicode.Han, r) }) >= 0
}

// embeddedTextFiles 展开 f 里 //go:embed 指令引来的文件 (相对 f 所在目录 dir; 目录取其下全部文件, all: 前缀照常), 只留文本文件.
func embeddedTextFiles(t *testing.T, f *ast.File, dir string) []string {
	t.Helper()
	var out []string
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			rest, ok := strings.CutPrefix(c.Text, "//go:embed ")
			if !ok {
				continue
			}
			for _, pat := range strings.Fields(rest) {
				matches, err := filepath.Glob(filepath.Join(dir, strings.TrimPrefix(pat, "all:")))
				if err != nil || len(matches) == 0 {
					t.Errorf("%s: //go:embed %s 没有匹配的文件 (%v)", dir, pat, err)
				}
				for _, m := range matches {
					err := filepath.WalkDir(m, func(p string, d fs.DirEntry, err error) error {
						if err != nil || d.IsDir() {
							return err
						}
						if b, err := os.ReadFile(p); err == nil && utf8.Valid(b) && !bytes.Contains(b, []byte{0}) {
							out = append(out, p)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
			}
		}
	}
	return out
}

// 运行时的文案全英文: 非测试 Go 源码的字符串字面量与 //go:embed 嵌入的文本资源不含汉字 (界面语言归控制台词表, 运行时不存本地化文案).
// 代码注释不算; 嵌入的 SQL 迁移只看语句, 不看 -- 注释行.
func TestRuntimeTextIsEnglish(t *testing.T) {
	var literals, embedded int
	err := filepath.WalkDir(runtimeRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				literals++
				if s, err := strconv.Unquote(lit.Value); err == nil && hasHan(s) {
					t.Errorf("%s: 字符串字面量含汉字 %q: 运行时文案写英文", fset.Position(lit.Pos()), s)
				}
			}
			return true
		})
		for _, p := range embeddedTextFiles(t, f, filepath.Dir(path)) {
			embedded++
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			for i, line := range strings.Split(string(b), "\n") {
				if strings.HasSuffix(p, ".sql") && strings.HasPrefix(strings.TrimSpace(line), "--") {
					continue
				}
				if hasHan(line) {
					t.Errorf("%s:%d: 嵌入的文本资源含汉字: 运行时文案写英文", filepath.ToSlash(p), i+1)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if literals < 1000 || embedded < 3 {
		t.Fatalf("扫描到 %d 个字符串字面量, %d 个嵌入文件: 守卫没有扫到该扫的", literals, embedded)
	}
}
