package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// handWrittenKeys 是文件里 tool.Def 字面量直接写的 Schema 与 Call. 内置工具只有一种写法 tool.Typed: 入参的 schema 由结构体推断,
// 解码也由它做; 直接写这两项只留给外部来的工具 (MCP 的 mcpclient; 插件宿主在 internal/plugin, 不在扫描范围里).
func handWrittenKeys(f *ast.File) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		sel, ok := lit.Type.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Def" {
			return true
		}
		if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "tool" {
			return true
		}
		for _, el := range lit.Elts {
			if kv, ok := el.(*ast.KeyValueExpr); ok {
				if key, ok := kv.Key.(*ast.Ident); ok && (key.Name == "Schema" || key.Name == "Call") {
					out = append(out, key.Name)
				}
			}
		}
		return true
	})
	return out
}

func TestBuiltinToolsAreDefinedWithTyped(t *testing.T) {
	root := filepath.Join("..", "agent")
	skip := map[string]bool{filepath.Join(root, "mcpclient"): true, filepath.Join(root, "tool"): true}
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if skip[path] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		scanned++
		for _, key := range handWrittenKeys(f) {
			t.Errorf("%s: 内置工具用 tool.Typed 定义, 不手写 tool.Def 的 %s", filepath.ToSlash(path), key)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("只扫到 %d 个文件: 扫描根或目录布局变了, 守卫没有生效", scanned)
	}
	keys := func(src string) string {
		f, err := parser.ParseFile(token.NewFileSet(), "", "package x\n"+src, 0)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(handWrittenKeys(f), ",")
	}
	if got := keys(`func f() tool.Def { return tool.Def{Name: "X", Schema: nil, Call: nil} }`); got != "Schema,Call" {
		t.Errorf("守卫没认出手写的 Schema 与 Call: %q", got)
	}
	if got := keys(`func f() tool.Def { return tool.Typed(tool.Def{Name: "X", ReadOnly: true}, nil) }`); got != "" {
		t.Errorf("守卫误伤了 tool.Typed: %q", got)
	}
}
