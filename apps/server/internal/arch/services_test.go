package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// writerPackages 是有 Service 的领域包（核心治理层与业务领域层）：写入只经它们的 Service。
var writerPackages = []string{
	"internal/organization", "internal/node",
	"internal/asset", "internal/survey", "internal/resource", "internal/finding",
	"internal/probe", "internal/bridge", "internal/expkit", "internal/browser",
	"internal/notification",
}

// parsePackage 解析一个包目录里的非测试文件。
func parsePackage(t *testing.T, fset *token.FileSet, rel string) []*ast.File {
	t.Helper()
	dir := filepath.Join("..", "..", rel)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, f)
	}
	if len(files) == 0 {
		t.Fatalf("no Go files in %s: the layout changed and the rule no longer applies", rel)
	}
	return files
}

// 领域包的仓储（Store）只在包内：不导出任何 *Store 类型或构造函数，适配层（router、plugin、hook、wiring）也不引用别的包的 Store；
// 写入与读取一律经 Service。
func TestDomainStoresStayInTheirPackage(t *testing.T) {
	fset := token.NewFileSet()
	for _, pkg := range writerPackages {
		for _, f := range parsePackage(t, fset, pkg) {
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.GenDecl:
					for _, s := range d.Specs {
						if ts, ok := s.(*ast.TypeSpec); ok && ts.Name.IsExported() && strings.HasSuffix(ts.Name.Name, "Store") {
							t.Errorf("%s exports the store type %s: keep it unexported and reach it through the Service", fset.Position(ts.Pos()), ts.Name.Name)
						}
					}
				case *ast.FuncDecl:
					if d.Recv == nil && d.Name.IsExported() && strings.HasSuffix(d.Name.Name, "Store") {
						t.Errorf("%s exports the store constructor %s: the Service builds its store", fset.Position(d.Pos()), d.Name.Name)
					}
				}
			}
		}
	}
	for _, pkg := range []string{"internal/router", "internal/plugin", "internal/hook", "internal/wiring"} {
		for _, f := range parsePackage(t, fset, pkg) {
			domains := map[string]bool{}
			for _, imp := range f.Imports {
				path, _ := strconv.Unquote(imp.Path.Value)
				for _, w := range writerPackages {
					if path == modulePrefix+w {
						name := filepath.Base(w)
						if imp.Name != nil {
							name = imp.Name.Name
						}
						domains[name] = true
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if se, ok := n.(*ast.SelectorExpr); ok {
					if x, ok := se.X.(*ast.Ident); ok && domains[x.Name] && strings.HasSuffix(se.Sel.Name, "Store") {
						t.Errorf("%s references %s.%s: adapters call the domain Service, never its store", fset.Position(se.Pos()), x.Name, se.Sel.Name)
					}
				}
				return true
			})
		}
	}
}

// 控制台事实与 Motive 只由 internal/hook 发：别处（领域包、router、plugin、wiring）不碰运行时的变更流（ChangeFact、ChangesHub）
// 也不调 Motive 的路由；写入经流水，hook 订阅流水后发。网桥就绪（节点隧道连断）不是库写入，由网桥领域经它的 Facts 端口交给 hook。
// 组装根 cmd/ocellus 建变更流并交给 hook。
func TestOnlyHookPublishesConsoleFactsAndCallsMotive(t *testing.T) {
	root := filepath.Join("..", "..")
	fset := token.NewFileSet()
	scanned := 0
	for _, top := range []string{"internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, top), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			rel, _ := filepath.Rel(root, p)
			rel = filepath.ToSlash(rel)
			pkg := filepath.ToSlash(filepath.Dir(rel))
			if pkg == "internal/hook" || pkg == "internal/arch" {
				return nil
			}
			f, err := parser.ParseFile(fset, p, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			scanned++
			facade := ""
			for _, imp := range f.Imports {
				if path, _ := strconv.Unquote(imp.Path.Value); path == runtimeFacade {
					facade = "runtime"
					if imp.Name != nil {
						facade = imp.Name.Name
					}
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					x, ok := n.X.(*ast.Ident)
					if !ok || facade == "" || x.Name != facade {
						return true
					}
					switch n.Sel.Name {
					case "ChangeFact":
						t.Errorf("%s builds a console fact: only internal/hook publishes them, after the journal commit", fset.Position(n.Pos()))
					case "ChangesHub", "NewChangesHub":
						if pkg != "cmd/ocellus" {
							t.Errorf("%s reaches the change stream: only internal/hook (and the root that builds it) may", fset.Position(n.Pos()))
						}
					}
				case *ast.BasicLit:
					if n.Kind == token.STRING && strings.Contains(n.Value, "/plugins/motive/") {
						t.Errorf("%s calls a Motive route: only internal/hook talks to Motive, from the journal", fset.Position(n.Pos()))
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 50 {
		t.Fatalf("only scanned %d Go files; check the scan root", scanned)
	}
}

// 领域 Service 的每个导出的写方法（自开写事务 InTx，记流水 tx.Record，或执行 INSERT / UPDATE / DELETE，含经本包别的函数间接做的）
// 带发起人 journal.Actor。例外是发起人由协议定下的两种：节点接口的方法（nodeProtocol 逐个列出：发起人是通过鉴权的那个节点），与只收
// ctx 的后台循环（发起人是 Service 自己的系统身份）；另有 unrecordedWrites 列出的有意不记流水的写。
func TestServiceWritesTakeAnActor(t *testing.T) {
	fset := token.NewFileSet()
	checked := 0
	writers := map[string]bool{}
	for _, pkg := range writerPackages {
		decls := map[string]*ast.FuncDecl{}
		for _, f := range parsePackage(t, fset, pkg) {
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
					decls[funcKey(fd)] = fd
				}
			}
		}
		writes := writingFuncs(decls)
		var bad []string
		for key, fd := range decls {
			if !strings.HasPrefix(key, "Service.") || !fd.Name.IsExported() || !writes[key] {
				continue
			}
			checked++
			writers[pkg+"."+key] = true
			if takesActor(fd) || nodeProtocol[pkg+"."+key] || unrecordedWrites[pkg+"."+key] || loopOnly(fd) {
				continue
			}
			bad = append(bad, fset.Position(fd.Pos()).String()+" "+pkg+"."+key)
		}
		sort.Strings(bad)
		for _, b := range bad {
			t.Errorf("%s writes but takes no journal.Actor: every write names who made it", b)
		}
	}
	if checked < 50 {
		t.Fatalf("only %d exported write methods found; the write detection no longer matches the code", checked)
	}
	for _, list := range []map[string]bool{nodeProtocol, unrecordedWrites} {
		for key := range list {
			if !writers[key] {
				t.Errorf("%s is excused from naming an actor but is no exported write method any more: drop it from the list", key)
			}
		}
	}
}

func funcKey(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	t := fd.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	if id, ok := t.(*ast.Ident); ok {
		return id.Name + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// writingFuncs 是包里会写的函数：自己调 InTx 或 tx.Record，执行写库的 SQL，或调了（按名字，方法按接收者类型）会写的同包函数。
func writingFuncs(decls map[string]*ast.FuncDecl) map[string]bool {
	writes := map[string]bool{}
	calls := map[string][]string{}
	for key, fd := range decls {
		recv, recvType := "", ""
		if fd.Recv != nil && len(fd.Recv.List[0].Names) > 0 {
			recv, recvType = fd.Recv.List[0].Names[0].Name, strings.SplitN(key, ".", 2)[0]
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			switch fn := ce.Fun.(type) {
			case *ast.SelectorExpr:
				x, _ := fn.X.(*ast.Ident)
				switch {
				case fn.Sel.Name == "InTx", fn.Sel.Name == "Record" && x != nil && x.Name == "tx", sqlCalls[fn.Sel.Name] && writesSQL(ce.Args):
					writes[key] = true
				case x != nil && x.Name == recv:
					calls[key] = append(calls[key], recvType+"."+fn.Sel.Name)
				default:
					// 嵌入的状态与同包的别的类型（s.core.x、s.store.y）：按方法名匹配同包任一非 Service 类型的方法。
					calls[key] = append(calls[key], "*."+fn.Sel.Name)
				}
			case *ast.Ident:
				calls[key] = append(calls[key], fn.Name)
			}
			return true
		})
	}
	for changed := true; changed; {
		changed = false
		for key, cs := range calls {
			if writes[key] {
				continue
			}
			for _, c := range cs {
				hit := writes[c]
				if name, ok := strings.CutPrefix(c, "*."); ok {
					for k := range writes {
						if strings.HasSuffix(k, "."+name) && !strings.HasPrefix(k, "Service.") {
							hit = true
						}
					}
				}
				if hit {
					writes[key], changed = true, true
					break
				}
			}
		}
	}
	return writes
}

func takesActor(fd *ast.FuncDecl) bool {
	for _, f := range fd.Type.Params.List {
		if se, ok := f.Type.(*ast.SelectorExpr); ok {
			if x, ok := se.X.(*ast.Ident); ok && x.Name == "journal" && se.Sel.Name == "Actor" {
				return true
			}
		}
	}
	return false
}

// nodeProtocol 是节点接口的写方法（领取，续约，回报，失败，交还）：发起人是通过鉴权的那个节点，由协议定下。按名字逐个列出，不按参数名
// 推断：替操作员执行的反应（如节点吊销后的 ReleaseNode）同样收节点编号，却要记下操作员。
var nodeProtocol = map[string]bool{
	"internal/survey.Service.Claim":     true,
	"internal/survey.Service.Renew":     true,
	"internal/survey.Service.Ingest":    true,
	"internal/survey.Service.Complete":  true,
	"internal/survey.Service.Fail":      true,
	"internal/survey.Service.Release":   true,
	"internal/probe.Service.Claim":      true,
	"internal/probe.Service.Renew":      true,
	"internal/probe.Service.Complete":   true,
	"internal/probe.Service.Fail":       true,
	"internal/probe.Service.Release":    true,
	"internal/node.Service.See":         true,
	"internal/node.Service.NoteVersion": true,
}

// unrecordedWrites 是有意不记流水，也就不收发起人的写方法。前四个都在别人开的事务里执行，发起人在那个事务自己的条目上：观测时间的刷新
// 不算变化（MarkScannedTx、MarkProbedTx），删除平面时彻底删掉早已软删的行（PurgeDeletedTx），平面归并时改节点所在的平面
// （RebindNetworkTx，节点行不逐行记）。其余是通知的消息队列与工作起止记录：由已记流水的变化或巡检引出，不是业务变化。
var unrecordedWrites = map[string]bool{
	"internal/asset.Service.MarkScannedTx":  true,
	"internal/asset.Service.MarkProbedTx":   true,
	"internal/node.Service.PurgeDeletedTx":  true,
	"internal/node.Service.RebindNetworkTx": true,

	"internal/notification.Service.NotifyFinding": true,
	"internal/notification.Service.NotifyGoal":    true,
	"internal/notification.Service.ObserveWork":   true,
	"internal/notification.Service.CloseWork":     true,
}

var sqlCalls = map[string]bool{"ExecContext": true, "QueryContext": true, "QueryRowContext": true}

var dml = regexp.MustCompile(`(?i)\b(INSERT\s+INTO|UPDATE\s+\w+(\s+\w+)?\s+SET|DELETE\s+FROM)\b`)

// writesSQL 报告调用的参数里有写库的 SQL 字面量（含拼接的）。
func writesSQL(args []ast.Expr) bool {
	found := false
	for _, a := range args {
		ast.Inspect(a, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING && dml.MatchString(lit.Value) {
				found = true
			}
			return !found
		})
	}
	return found
}

// loopOnly 报告方法是不是只收一个 context.Context 的后台循环。
func loopOnly(fd *ast.FuncDecl) bool {
	ps := fd.Type.Params.List
	if len(ps) != 1 || len(ps[0].Names) > 1 {
		return false
	}
	se, ok := ps[0].Type.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	x, ok := se.X.(*ast.Ident)
	return ok && x.Name == "context" && se.Sel.Name == "Context"
}
