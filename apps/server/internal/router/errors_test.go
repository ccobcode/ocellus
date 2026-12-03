package router

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/httpx"
)

// 错误表里没有被前面的行遮住的行: Fail 取第一行认得错误的, 更具体的哨兵 (errors.Is(后, 前)) 排在后面就永远轮不到, 它的键到不了
// 控制台. 包里每张错误表都在这里列着.
func TestErrorTablesHaveNoShadowedRows(t *testing.T) {
	tables := map[string]httpx.Errors{
		"ownStatus":          ownStatus,
		"organizationErrors": organizationErrors,
		"resourceErrors":     resourceErrors,
		"findingErrors":      findingErrors,
		"dockerErrors":       dockerErrors,
		"expkitErrors":       expkitErrors,
		"browserErrors":      browserErrors,
		"graphErrors":        graphErrors,
	}
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range f.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				vs := spec.(*ast.ValueSpec)
				typ := vs.Type
				if typ == nil && len(vs.Values) == 1 {
					if lit, ok := vs.Values[0].(*ast.CompositeLit); ok {
						typ = lit.Type
					}
				}
				if sel, ok := typ.(*ast.SelectorExpr); !ok || sel.Sel.Name != "Errors" {
					continue
				}
				for _, id := range vs.Names {
					if _, listed := tables[id.Name]; !listed {
						t.Errorf("%s: error table %s is not listed in TestErrorTablesHaveNoShadowedRows", name, id.Name)
					}
				}
			}
		}
	}
	for name, table := range tables {
		for i, later := range table {
			for _, earlier := range table[:i] {
				if errors.Is(later.Err, earlier.Err) {
					t.Errorf("%s: the row for %q is shadowed by the earlier row for %q", name, later.Err, earlier.Err)
				}
			}
		}
	}
}

// 单条记录的接口不收组织范围: 记录的组织是记录自己的事实, 根台账与组织工作台读写的是同一条 (会话工具的范围来自会话所属的组织).
func TestSingleRecordRoutesTakeNoOrganizationScope(t *testing.T) {
	e := newE2E(t)
	a, b := e.org(t, "RecordScopeA"), e.org(t, "RecordScopeB")
	var resource struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/resources", map[string]any{"organization_id": a.ID, "kind": "anthropic", "password": "sk-ant-scope"}, &resource); code != http.StatusCreated {
		t.Fatalf("create resource = %d", code)
	}
	var f struct {
		ID int64 `json:"id"`
	}
	if code := e.do(t, "POST", "/api/v1/findings", map[string]any{"organization_id": a.ID, "title": "Scoped", "severity": "low", "category": "broken-access-control"}, &f); code != http.StatusCreated {
		t.Fatalf("create finding = %d", code)
	}
	for _, path := range []string{"/api/v1/resources/%d?organization_id=%d", "/api/v1/resources/%d/value?organization_id=%d", "/api/v1/findings/%d?organization_id=%d"} {
		id := resource.ID
		if strings.HasPrefix(path, "/api/v1/findings") {
			id = f.ID
		}
		if code, body := e.doRaw(t, "GET", fmt.Sprintf(path, id, b.ID), nil, nil); code != http.StatusOK {
			t.Fatalf("GET %s with another organization = %d %s", fmt.Sprintf(path, id, b.ID), code, body)
		}
	}
}
