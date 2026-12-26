// Package arch 强制校验 Ocellus 领域的后端包清单，单向依赖边界，运行时边界，数据库驱动边界与外部进程环境隔离。runtime/ 子树的内部结构由
// runtime/internal/arch 守着；这里守它与 Ocellus 领域之间的边界。
package arch

import (
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

const (
	modulePrefix  = "github.com/ccobcode/ocellus/"
	runtimeFacade = modulePrefix + "runtime"
)

var expectedPackages = map[string]string{
	"cmd/ocellus":            "root",
	"cmd/ocellus-node":       "root",
	"cmd/ocellus-workspace":  "root",
	"internal/config":        "leaf",
	"internal/auth":          "leaf",
	"internal/pgdb":          "leaf",
	"internal/pgdb/pgdbtest": "leaf",
	"internal/docker":        "leaf",
	"internal/rule":          "leaf",
	"internal/nodeapi":       "leaf",
	"internal/dialer":        "leaf",
	"internal/prober":        "leaf",
	"internal/scanner":       "leaf",
	"internal/journal":       "leaf",
	"internal/nodeexec":      "nodeexec",
	"internal/organization":  "governance",
	"internal/node":          "governance",
	"internal/asset":         "domain",
	"internal/survey":        "domain",
	"internal/resource":      "domain",
	"internal/finding":       "domain",
	"internal/probe":         "domain",
	"internal/bridge":        "domain",
	"internal/expkit":        "domain",
	"internal/browser":       "domain",
	"internal/notification":  "domain",
	"internal/hook":          "adapter",
	"internal/plugin":        "adapter",
	"internal/router":        "adapter",
	"internal/wiring":        "adapter",
}

var layerRank = map[string]int{
	"leaf":       0,
	"nodeexec":   1,
	"governance": 1,
	"domain":     2,
	"adapter":    3,
	"root":       4,
}

// nodePackages 是节点程序（cmd/ocellus-node 与它的执行端 internal/nodeexec）的代码，跑在中心之外的机器上：只引用 nodeImports 与公开叶子包，
// 不碰 Ocellus 的库与领域包；internal/nodeexec 也只给 cmd/ocellus-node 用。
var nodePackages = map[string]bool{
	"cmd/ocellus-node":  true,
	"internal/nodeexec": true,
}

// nodeImports 是节点程序可以引用的 Ocellus 包：执行端、节点接口的线上契约、拨号链、探针执行器、扫描器与可复用指纹规则库。
var nodeImports = map[string]bool{
	"internal/nodeexec": true,
	"internal/nodeapi":  true,
	"internal/dialer":   true,
	"internal/prober":   true,
	"internal/rule":     true,
	"internal/scanner":  true,
}

// dockerAllowedPackages 是唯一允许直接引用 Docker Engine SDK（github.com/moby/moby/...）的 Ocellus 包；
// 其余领域包（含 internal/expkit）全部经统一 Docker 管理层 internal/docker 执行容器与镜像操作。
var dockerAllowedPackages = map[string]bool{
	"internal/docker": true,
}

var sqlAllowedPackages = map[string]bool{
	"cmd/ocellus":            true,
	"internal/pgdb":          true,
	"internal/pgdb/pgdbtest": true, // 只给测试：在测试服务器上建一个包独占的库
	"internal/journal":       true,
	"internal/prober":        true, // 探针执行器经内存 DialContext 用数据库驱动只读探测被测数据库，不连接中心业务库（业务表归属由 tables_test.go 守卫）
	"internal/organization":  true,
	"internal/node":          true,
	"internal/asset":         true,
	"internal/survey":        true,
	"internal/resource":      true,
	"internal/finding":       true,
	"internal/probe":         true,
	"internal/bridge":        true,
	"internal/expkit":        true,
	"internal/browser":       true,
	"internal/notification":  true,
	"internal/wiring":        true, // 组装各领域 Service 时传递库连接（*sql.DB），自己不执行 SQL
}

// sharedLeaves 是运行时公开给整个后端的叶子包：JSON 信封与请求解码（httpx），第三方进程的环境（procenv），Docker Engine
// socket 的查找（dockersock）。Ocellus 领域的任何包都可以用。
var sharedLeaves = map[string]bool{
	runtimeFacade + "/httpx":      true,
	runtimeFacade + "/procenv":    true,
	runtimeFacade + "/dockersock": true,
}

// runtimeAllowedPackages 是可以引用运行时门面（runtime）的 Ocellus 包；runtime/internal 由 Go 的 internal 规则挡在运行时之外。
var runtimeAllowedPackages = map[string]bool{
	"cmd/ocellus":           true,
	"cmd/ocellus-workspace": true,
	"internal/hook":         true,
	"internal/plugin":       true,
	"internal/router":       true,
	"internal/wiring":       true,
}

func isDatabaseLib(imp string) bool {
	return imp == "database/sql" ||
		strings.HasPrefix(imp, "database/sql/") ||
		strings.HasPrefix(imp, "github.com/jackc/pgx") ||
		strings.HasPrefix(imp, "modernc.org/sqlite") ||
		strings.HasPrefix(imp, "github.com/pressly/goose")
}

func TestLayering(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := map[string]bool{}

	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (d.Name() == "tmp" || d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			if p == filepath.Join(root, "runtime") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if pkg == "internal/arch" {
			return nil
		}
		seen[pkg] = true
		fromLayer, ok := expectedPackages[pkg]
		if !ok {
			t.Errorf("unregistered Go package %q: declare its layer in internal/arch/arch_test.go", pkg)
			return nil
		}

		src, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		file, err := parser.ParseFile(fset, rel, src, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imp := range file.Imports {
			dep := strings.Trim(imp.Path.Value, `"`)
			if isDatabaseLib(dep) && !sqlAllowedPackages[pkg] {
				t.Errorf("%s (%s) must not import database library %q directly", rel, pkg, dep)
				continue
			}
			if strings.HasPrefix(dep, "modernc.org/sqlite") {
				t.Errorf("%s (%s) must not import sqlite directly; Ocellus uses PostgreSQL only", rel, pkg)
				continue
			}
			if dep == "os/exec" {
				t.Errorf("%s (%s) must not import os/exec; Ocellus executes containers via internal/docker and workspace commands via runtime", rel, pkg)
				continue
			}
			if (strings.HasPrefix(dep, "github.com/moby/moby/") || strings.HasPrefix(dep, "github.com/docker/docker/")) && !dockerAllowedPackages[pkg] {
				t.Errorf("%s (%s) must not import Docker SDK %q directly; route container and image operations through internal/docker", rel, pkg, dep)
				continue
			}
			if sharedLeaves[dep] {
				continue
			}
			if dep == runtimeFacade || strings.HasPrefix(dep, runtimeFacade+"/") {
				// 沙箱辅助程序只引它自己的入口 runtime/workspace（不连带运行时的其余部分），别的边界包只引门面 runtime。
				entry := runtimeFacade
				if pkg == "cmd/ocellus-workspace" {
					entry = runtimeFacade + "/workspace"
				}
				if dep != entry || !runtimeAllowedPackages[pkg] {
					t.Errorf("%s (%s) must reach the runtime only via %s, got %q", rel, pkg, entry, dep)
				}
				continue
			}
			if !strings.HasPrefix(dep, modulePrefix) {
				continue
			}
			target := strings.TrimPrefix(dep, modulePrefix)
			toLayer, known := expectedPackages[target]
			if !known {
				t.Errorf("%s imports unknown internal package %q", rel, target)
				continue
			}
			if nodePackages[pkg] && !nodeImports[target] {
				t.Errorf("%s (%s) is node program code and may import only internal/nodeexec, internal/nodeapi, internal/rule, internal/scanner and the public leaves, got %q", rel, pkg, target)
				continue
			}
			if toLayer == "nodeexec" && pkg != "cmd/ocellus-node" {
				t.Errorf("%s (%s) must not import the node program package %q; only cmd/ocellus-node runs it", rel, pkg, target)
				continue
			}
			if fromLayer == "leaf" && !(target == "internal/rule" && (pkg == "internal/nodeapi" || pkg == "internal/scanner" || pkg == "internal/prober")) &&
				!(pkg == "internal/prober" && (target == "internal/nodeapi" || target == "internal/dialer")) &&
				!(pkg == "internal/pgdb/pgdbtest" && target == "internal/pgdb") {
				t.Errorf("%s (%s) is a leaf package and must not import internal package %q", rel, pkg, target)
				continue
			}
			if fromLayer == "domain" && toLayer == "domain" && pkg != target {
				t.Errorf("%s (%s) must not cross-import sibling domain package %q; coordinate in adapter layer", rel, pkg, target)
				continue
			}
			if layerRank[fromLayer] < layerRank[toLayer] {
				t.Errorf("%s (%s, %s) must not import higher layer %q (%s)", rel, pkg, fromLayer, target, toLayer)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for pkg := range expectedPackages {
		if !seen[pkg] {
			t.Errorf("registered package %q was not found on disk", pkg)
		}
	}
	if t.Failed() {
		var list []string
		for k := range seen {
			list = append(list, k)
		}
		sort.Strings(list)
		t.Logf("scanned packages: %v", list)
	}
}

// 运行时（runtime/ 子树、含测试）不引用 Ocellus 领域的包：Ocellus 领域依赖运行时，反过来不行。
func TestRuntimeImportsNoOcellusPackage(t *testing.T) {
	root, err := filepath.Abs("../../runtime")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	scanned := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(d.Name(), ".go") {
			return err
		}
		file, err := parser.ParseFile(fset, p, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		scanned++
		for _, imp := range file.Imports {
			dep := strings.Trim(imp.Path.Value, `"`)
			if strings.HasPrefix(dep, modulePrefix) && dep != runtimeFacade && !strings.HasPrefix(dep, runtimeFacade+"/") {
				rel, _ := filepath.Rel(root, p)
				t.Errorf("runtime/%s imports Ocellus domain package %q", filepath.ToSlash(rel), dep)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned == 0 {
		t.Fatal("no runtime Go files scanned: the layout changed and the rule no longer applies")
	}
}
