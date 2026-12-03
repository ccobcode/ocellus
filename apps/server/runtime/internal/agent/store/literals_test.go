package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/question"
)

// 提问的状态只以常量出现: 写到问题表的 SQL 文本里不出现提问状态的字面量 (用参数).
func TestQuestionSQLCarriesNoStatusLiterals(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	hits := 0
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING || !strings.Contains(lit.Value, "agent_user_questions") {
				return true
			}
			hits++
			for _, v := range []string{question.StatusOpen, question.StatusAnswered, question.StatusCancelled} {
				if strings.Contains(lit.Value, "'"+v+"'") {
					t.Errorf("%s: 问题表的 SQL 里写了状态字面量 '%s' (用参数)", fset.Position(lit.Pos()), v)
				}
			}
			return true
		})
	}
	if hits == 0 {
		t.Fatal("没扫到问题表的 SQL")
	}
}
