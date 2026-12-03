package arch

// store 暴露的三个原始查询方法 (ExecContext, QueryContext, QueryRowContext) 只给兄弟持久化包 runstore 用: 其余的包
// (Harness, Automator 引擎, api, Plugin, 入口, 测试 ...) 只经 store 里有名字的方法读写自己的表, 不能在业务代码里直接写 SQL.
// 这两个包各自只写自己是主人的表 (见 table_owners_test.go 的 tableOwners).
//
// 这条规则用 go/types 判断调用的接收者是不是 store.Store, 不按方法名: 按名字会误伤 *sql.DB 之类的无关类型, 也拦不住
// 嵌入了 *store.Store 的包装类型 (提升的方法), 方法值 (st.QueryContext 不加括号) 和方法表达式 ((*store.Store).QueryContext).
// 类型信息来自 `go list` 的包图 (含测试变体: 测试文件里的调用也拦) 加上进程内的源码类型检查, 不依赖构建缓存里的编译产物.
//
// 已知的边界: 把 *store.Store 当作某个带这些方法的接口值再调用, 类型上看接收者是接口, 不会被发现 —— 要这样做必须先把 store 传进
// 去, 而 store 只允许 runstore 与 Harness / 引擎等按名字用它; 守卫的目标是"业务代码里直接写 SQL"这一件事.

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// rawQueryMethods 是 store.Store 上只许 store 与 runstore 使用的方法.
var rawQueryMethods = map[string]bool{"ExecContext": true, "QueryContext": true, "QueryRowContext": true}

// rawCall 是一处对 store 原始查询方法的引用 (调用, 方法值或方法表达式).
type rawCall struct {
	pos    token.Position
	method string
}

// rawStoreCalls 找出已类型检查的文件里所有对 storePath 包里 Store 类型的原始查询方法的引用. 接收者按方法声明的类型认定
// (types.Selection.Obj 的签名), 所以提升自嵌入字段的方法, 方法值与方法表达式都能认出来; 同名的别的类型 (sql.DB, 接口) 不算.
func rawStoreCalls(fset *token.FileSet, info *types.Info, files []*ast.File, storePath string) []rawCall {
	var out []rawCall
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok || !rawQueryMethods[sel.Sel.Name] {
				return true
			}
			s := info.Selections[sel]
			if s == nil {
				return true
			}
			fn, ok := s.Obj().(*types.Func)
			if !ok {
				return true
			}
			sig, ok := fn.Type().(*types.Signature)
			if !ok || sig.Recv() == nil {
				return true
			}
			rt := sig.Recv().Type()
			if p, ok := rt.(*types.Pointer); ok {
				rt = p.Elem()
			}
			if named, ok := rt.(*types.Named); ok && named.Obj().Name() == "Store" && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == storePath {
				out = append(out, rawCall{pos: fset.Position(sel.Pos()), method: sel.Sel.Name})
			}
			return true
		})
	}
	return out
}

// TestRawStoreQueryDetection 守住检测本身 (用合成的源码, 不依赖真实的包图): 直接调用, 嵌入提升, 方法值, 方法表达式都认得出,
// 同名的无关类型与 Store 上别的方法不误报. 检测写错 (恒不报) 的话, 下面对真实代码的扫描就是空转.
func TestRawStoreQueryDetection(t *testing.T) {
	const storePath = "example.com/m/internal/agent/store"
	fset := token.NewFileSet()
	check := func(path, src string, imports map[string]*types.Package) (*types.Package, *types.Info, []*ast.File) {
		f, err := parser.ParseFile(fset, path+".go", src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		info := &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
		conf := types.Config{Importer: mapImporter(imports)}
		pkg, err := conf.Check(path, fset, []*ast.File{f}, info)
		if err != nil {
			t.Fatalf("合成的包 %s 类型检查失败: %v", path, err)
		}
		return pkg, info, []*ast.File{f}
	}
	storePkg, _, _ := check(storePath, `package store
type Store struct{}
func (s *Store) ExecContext(ctx int, q string) error     { return nil }
func (s *Store) QueryContext(ctx int, q string) error    { return nil }
func (s *Store) QueryRowContext(ctx int, q string) error { return nil }
func (s *Store) Ping() error                             { return nil }`, nil)
	_, info, files := check("example.com/m/client", `package client
import "`+storePath+`"
type wrapper struct{ *store.Store }
type other struct{}
func (other) QueryContext(ctx int, q string) error { return nil }
type iface interface{ QueryContext(ctx int, q string) error }
func f(st *store.Store, w wrapper, o other, i iface) {
	st.QueryContext(0, "")
	w.ExecContext(0, "")
	_ = st.QueryRowContext
	_ = (*store.Store).ExecContext
	o.QueryContext(0, "")
	i.QueryContext(0, "")
	_ = st.Ping()
}`, map[string]*types.Package{storePath: storePkg})
	got := rawStoreCalls(fset, info, files, storePath)
	var methods []string
	for _, c := range got {
		methods = append(methods, c.method)
	}
	if want := "QueryContext ExecContext QueryRowContext ExecContext"; strings.Join(methods, " ") != want {
		t.Fatalf("检测到 %v, want %s (直接调用, 嵌入提升, 方法值, 方法表达式; 不含无关类型, 接口与 Ping)", methods, want)
	}
	// 换一个 storePath: 同名类型但不是 store 包的 Store 不算.
	if other := rawStoreCalls(fset, info, files, "example.com/m/other/store"); len(other) != 0 {
		t.Fatalf("别的包里同名的 Store 不该算: %v", other)
	}
}

type mapImporter map[string]*types.Package

func (m mapImporter) Import(path string) (*types.Package, error) {
	if p, ok := m[path]; ok {
		return p, nil
	}
	return nil, &importError{path}
}

type importError struct{ path string }

func (e *importError) Error() string { return "合成的测试里没有包 " + e.path }

// listedPkg 是 `go list -json` 的一个条目 (只取用到的字段). 带 -test 时, 有测试的包会多出测试变体: 键形如
// "pkg [pkg.test]" (包本身加上它的 _test.go), "pkg_test [pkg.test]" (外部测试包), 以及被测试变体牵连, 需要重新编译的依赖者.
type listedPkg struct {
	ImportPath string
	Dir        string
	GoFiles    []string
	Imports    []string
	ImportMap  map[string]string
	Standard   bool
	ForTest    string
	Module     *struct {
		Path      string
		GoVersion string
	}
	Error *struct{ Err string }
}

// plainPath 去掉测试变体的后缀 ("pkg [pkg.test]" -> "pkg"): 类型检查用它作包路径, 这样同一个包的不同变体在类型信息里路径一致.
func plainPath(key string) string {
	if i := strings.Index(key, " ["); i >= 0 {
		return key[:i]
	}
	return key
}

// loader 按 `go list` 的包图在进程内做类型检查: 模块里的包检查函数体 (要看调用), 标准库与第三方包只要接口 (忽略函数体, 错误不计).
type loader struct {
	t       *testing.T
	mod     string // 运行时目录的 import 路径, 不带结尾的斜杠
	fset    *token.FileSet
	pkgs    map[string]*listedPkg
	units   map[string]*unit
	reaches map[string]int // 0 未算, 1 算过且不可达, 2 可达 store, 3 正在算
}

// unit 是一个已类型检查的包 (或测试变体).
type unit struct {
	pkg   *types.Package
	info  *types.Info
	files []*ast.File
	errs  []error
}

func newLoader(t *testing.T, root, mod string) *loader {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	cmd := exec.Command(goBin, "list", "-e", "-deps", "-test",
		"-json=ImportPath,Dir,GoFiles,Imports,ImportMap,Standard,ForTest,Module,Error", "./...")
	cmd.Dir = root
	// 关掉 cgo: 标准库与依赖用纯 Go 的实现, 不必在进程内处理 import "C"; 公开的接口一致, 不影响对 store 的判断.
	cmd.Env = append(cmd.Environ(), "CGO_ENABLED=0")
	out, err := cmd.Output()
	if err != nil {
		msg := err.Error()
		if ee, ok := err.(*exec.ExitError); ok {
			msg += ": " + string(ee.Stderr)
		}
		t.Fatalf("go list 失败, 无法取得包图做类型检查 (不能静默跳过): %s", msg)
	}
	l := &loader{t: t, mod: strings.TrimSuffix(mod, "/"), fset: token.NewFileSet(), pkgs: map[string]*listedPkg{}, units: map[string]*unit{}, reaches: map[string]int{}}
	dec := json.NewDecoder(strings.NewReader(string(out)))
	for dec.More() {
		var p listedPkg
		if err := dec.Decode(&p); err != nil {
			t.Fatalf("解析 go list 的输出失败: %v", err)
		}
		l.pkgs[p.ImportPath] = &p
	}
	return l
}

// isModule 报告 p 是不是运行时目录 (l.mod 之下) 的包: 只有它们检查函数体, 别的包 (标准库, 第三方, Ocellus 领域) 只要接口.
func (l *loader) isModule(p *listedPkg) bool {
	path := plainPath(p.ImportPath)
	return !p.Standard && p.Module != nil && (path == l.mod || strings.HasPrefix(path, l.mod+"/"))
}

// resolve 把一个包里的源码 import 路径解析成包图里的键 (vendor 映射, 以及测试变体对被测包的替换).
func (p *listedPkg) resolve(path string) string {
	if r, ok := p.ImportMap[path]; ok {
		return r
	}
	return path
}

// reachesStore 报告一个包 (变体) 是不是直接或间接依赖 storePath: 不依赖的包类型信息里根本不会出现 store.Store, 不必检查它.
func (l *loader) reachesStore(key, storePath string) bool {
	switch l.reaches[key] {
	case 1, 3:
		return false
	case 2:
		return true
	}
	l.reaches[key] = 3
	p := l.pkgs[key]
	found := plainPath(key) == storePath
	if p != nil && !found {
		for _, imp := range p.Imports {
			if l.reachesStore(p.resolve(imp), storePath) {
				found = true
				break
			}
		}
	}
	if found {
		l.reaches[key] = 2
	} else {
		l.reaches[key] = 1
	}
	return found
}

// load 对 key 对应的包做类型检查 (递归地先检查它依赖的包). 模块里的包检查失败就是代码本身有错, 由调用方报告.
func (l *loader) load(key string) *unit {
	if u, ok := l.units[key]; ok {
		return u
	}
	p := l.pkgs[key]
	if p == nil {
		l.t.Fatalf("包图里没有 %s: go list 的输出不完整", key)
	}
	u := &unit{}
	l.units[key] = u // 先占位: 防 import 环无限递归 (go list 保证无环)
	module := l.isModule(p)
	for _, name := range p.GoFiles {
		if f, err := parser.ParseFile(l.fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution); err == nil {
			u.files = append(u.files, f)
		} else if module {
			u.errs = append(u.errs, err)
		}
	}
	path := plainPath(key)
	if path == "unsafe" {
		u.pkg = types.Unsafe
		return u
	}
	conf := types.Config{
		Importer:         importFunc(func(imp string) (*types.Package, error) { return l.importFor(p, imp) }),
		IgnoreFuncBodies: !module,
		Error:            func(err error) { u.errs = append(u.errs, err) },
	}
	if p.Module != nil && p.Module.GoVersion != "" {
		conf.GoVersion = "go" + p.Module.GoVersion
	}
	if module {
		u.info = &types.Info{Selections: map[*ast.SelectorExpr]*types.Selection{}}
	}
	u.pkg, _ = conf.Check(path, l.fset, u.files, u.info)
	return u
}

func (l *loader) importFor(from *listedPkg, imp string) (*types.Package, error) {
	if imp == "unsafe" {
		return types.Unsafe, nil
	}
	key := from.resolve(imp)
	if _, ok := l.pkgs[key]; !ok {
		return nil, &importError{key}
	}
	u := l.load(key)
	if u.pkg == nil {
		return nil, &importError{key}
	}
	return u.pkg, nil
}

type importFunc func(string) (*types.Package, error)

func (f importFunc) Import(path string) (*types.Package, error) { return f(path) }

// scanTarget 是要检查文件的一个单元: 键, 要扫的文件 (全部, 或只有 _test.go), 以及它属于哪个目录的包 (白名单按它判断).
type scanTarget struct {
	key      string
	testOnly bool   // 在包内测试变体里, 非测试文件已经由普通变体扫过
	pkg      string // 不含测试变体后缀与 _test 的包路径
}

// targets 列出模块里所有需要扫描的单元: 普通包的全部文件, 包内测试变体的 _test.go 文件, 外部测试包 (_test) 的全部文件.
// 被测试变体牵连而重新编译的依赖者 (文件与普通包相同) 不重复扫.
func (l *loader) targets() []scanTarget {
	var out []scanTarget
	for key, p := range l.pkgs {
		if !l.isModule(p) || strings.HasSuffix(plainPath(key), ".test") {
			continue
		}
		path := plainPath(key)
		switch {
		case p.ForTest == "":
			out = append(out, scanTarget{key: key, pkg: path})
		case path == p.ForTest:
			out = append(out, scanTarget{key: key, testOnly: true, pkg: path})
		case path == p.ForTest+"_test":
			out = append(out, scanTarget{key: key, pkg: p.ForTest})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].key < out[j].key })
	return out
}

// TestRawStoreQueriesOnlyInStoreAndRunstore: store 的原始查询方法只有 store 自己与 runstore 可以用, 其余所有包 (含测试文件) 不得引用.
func TestRawStoreQueriesOnlyInStoreAndRunstore(t *testing.T) {
	mod := modulePath(t)
	storePath := mod + "internal/agent/store"
	allowed := map[string]bool{storePath: true, mod + "internal/agent/runstore": true}
	l := newLoader(t, filepath.Join("..", ".."), mod)

	// 模块里没有错误: 包图加载失败, 或类型检查不过, 都是代码本身有问题 (go build 也过不了), 明确报出是哪个包, 而不是悄悄少扫一部分.
	var scanned []string
	testFiles := 0
	scannedPkgs := map[string]bool{}
	allowedHits := map[string]int{}
	skipped := 0
	for _, tg := range l.targets() {
		p := l.pkgs[tg.key]
		if p.Error != nil {
			t.Fatalf("包 %s 加载失败 (先让 go build ./... 通过): %s", tg.key, p.Error.Err)
		}
		if !l.reachesStore(tg.key, storePath) {
			skipped++ // 不依赖 store, 类型信息里不会有 store.Store
			continue
		}
		u := l.load(tg.key)
		for _, err := range u.errs {
			t.Errorf("包 %s 类型检查失败 (先让 go build ./... 通过, 守卫要靠类型信息): %v", tg.key, err)
		}
		files := u.files
		if tg.testOnly {
			files = nil
		}
		for _, f := range u.files {
			if strings.HasSuffix(l.fset.Position(f.Package).Filename, "_test.go") {
				testFiles++
				if tg.testOnly {
					files = append(files, f)
				}
			}
		}
		calls := rawStoreCalls(l.fset, u.info, files, storePath)
		scanned = append(scanned, tg.key)
		scannedPkgs[strings.TrimPrefix(tg.pkg, mod)] = true
		if allowed[tg.pkg] {
			for _, c := range calls {
				allowedHits[strings.TrimPrefix(tg.pkg, mod)+"."+c.method]++
			}
			continue
		}
		for _, c := range calls {
			t.Errorf("%s: 不得引用 store 的原始查询 %s: 只有 store 与 runstore 可以直接写 SQL, 其余包经 store 里有名字的方法读写自己的表", c.pos, c.method)
		}
	}
	if t.Failed() {
		return
	}

	// 防空转: 类型检查悄悄失败 (包图缺了, 接收者认不出), 上面就会变成恒过. 这些包一定依赖 store, 必须被扫到;
	// 白名单里的 runstore 一定在用这三个方法, 检测必须看得到它们 —— 看不到说明检测本身坏了.
	for _, pkg := range []string{
		"internal/agent", "internal/agent/harness", "internal/agent/automator", "internal/agent/api", "internal/agent/modelport",
		"internal/plugin", "internal/agent/runstore", "internal/agent/store",
	} {
		if !scannedPkgs[pkg] {
			t.Errorf("没有扫到包 %s: 包图或 reachesStore 变了, 守卫没有生效", pkg)
		}
	}
	for m := range rawQueryMethods {
		if allowedHits["internal/agent/runstore."+m] == 0 {
			t.Errorf("没在 runstore 里看到对 store.%s 的引用: 类型检查没有认出接收者, 守卫空转", m)
		}
	}
	// 测试文件也在守卫范围内 (harness, automator 的测试都依赖 store): 一个都没扫到说明测试变体没有被加载.
	if len(scanned) < 10 || testFiles < 5 {
		t.Errorf("只扫描了 %d 个单元, %d 个测试文件 (%v): 守卫没有生效", len(scanned), testFiles, scanned)
	}
	t.Logf("扫描 %d 个单元 (含 %d 个测试文件), 跳过 %d 个不依赖 store 的单元: %v; 白名单内的引用 %v", len(scanned), testFiles, skipped, scanned, allowedHits)
}
