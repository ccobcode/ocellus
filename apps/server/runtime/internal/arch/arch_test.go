// Package arch 守住运行时 (apps/server/runtime) 的分层: 谁可以依赖谁.
//
// 规则写成测试, 分层就不会在不经意间被改乱. 用 go/parser 只读 import 表, 不依赖构建缓存. 运行时与 Ocellus 领域之间的边界
// (运行时不引用 Ocellus 领域的包, Ocellus 领域只经门面 runtime 进来) 由 Ocellus 领域的 internal/arch 守着.
//
// 扫描跳过 *_test.go: 测试是调用方, 不是发布产物.
package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// runtimeRoot 是运行时目录 (apps/server/runtime): 包名都相对它写, 门面本身记作 "runtime".
var runtimeRoot = filepath.Join("..", "..")

// expected 是运行时的全部非测试 Go 包 (子模块不算, 见 submodule). 扫描结果必须与它完全一致:
// 新增包时强制在此登记, 由作者决定它属于哪一层, 而不是悄悄逃过规则.
var expected = map[string]bool{
	"runtime":             true,
	"workspace":           true,
	"internal/event":      true,
	"internal/changes":    true,
	"internal/home":       true,
	"internal/locale":     true,
	"internal/clientscan": true,
	"httpx":               true,
	"internal/backoff":    true,
	"procenv":             true,
	"dockersock":          true,
	"internal/clip":       true,
	"internal/sqldb":      true,
}

func TestLayering(t *testing.T) {
	mod := modulePath(t)
	files := scan(t, mod)

	seen := map[string]bool{}
	for _, f := range files {
		if !submodule(f.pkg) {
			seen[f.pkg] = true
		}
		for _, dep := range sortedKeys(f.deps) {
			if why := violation(f.pkg, dep, mod); why != "" {
				t.Errorf("%s (%s) 不得依赖 %s: %s", f.rel, f.pkg, dep, why)
			}
		}
	}

	if len(seen) != len(expected) {
		t.Errorf("扫描到 %d 个包, want %d: %v", len(seen), len(expected), sortedKeys(seen))
	}
	for pkg := range expected {
		if !seen[pkg] {
			t.Errorf("未扫到包 %s: 扫描根或目录布局变了", pkg)
		}
	}
	for pkg := range seen {
		if !expected[pkg] {
			t.Errorf("新包 %s 未登记: 请在 expected 中声明它属于哪一层", pkg)
		}
	}
}

// leaves 是公共词汇, 运行时目录, 库的打开方式与各种基础设施: 不认识其它内部包.
var leaves = map[string]bool{
	"internal/home": true, "internal/locale": true, "httpx": true, "internal/backoff": true,
	"procenv": true, "dockersock": true, "internal/clip": true, "internal/sqldb": true, "internal/clientscan": true,
}

// violation 返回规则说明; 空串表示允许. 规则按捕捉范围从窄到宽排列.
func violation(pkg, dep, mod string) string {
	internal := strings.HasPrefix(dep, mod)
	in := strings.TrimPrefix(dep, mod)
	facade := strings.TrimSuffix(mod, "/")

	// R1: 叶子包不得认识其它内部包.
	if leaves[pkg] && internal {
		return "叶子包不得依赖内部包"
	}
	// R2: 子包反向依赖父包 —— Go 允许且不成环, 但子包将无法独立演进; 父包一旦 import 子包即成环.
	if internal && strings.HasPrefix(pkg, in+"/") {
		return "子包不得依赖父包"
	}
	// R3: SQL 与数据库驱动的细节只在 sqldb 与 Agent 的持久化层 (store 及其测试库辅助, runstore; 它们各写哪些表由
	// table_owners_test.go 管); Agent 的装配根只经手连接池 (*sql.DB) 交给 store.
	if isDatabaseLib(dep) && pkg != "internal/sqldb" && !agentPersistence(pkg) && !(pkg == "internal/agent" && dep == "database/sql") {
		return "SQL 与数据库驱动只能出现在 sqldb 与 Agent 的持久化层"
	}
	// R4: 门面 runtime 与沙箱辅助程序的入口 workspace 是运行时对外的入口, 内部包不得依赖它们.
	if (dep == facade || dep == mod+"workspace") && pkg != "runtime" && pkg != "workspace" {
		return "内部包不得依赖运行时的入口 (runtime, workspace)"
	}
	// R5: 基础设施不感知 Agent 模块, editor 与插件宿主, 由门面 runtime 装配它们,
	// 沙箱辅助程序的入口 workspace 只引 editor 的执行层.
	if submodule(in) && !submodule(pkg) && pkg != "runtime" && !(pkg == "workspace" && in == "internal/editor/remote") {
		return "基础设施不得依赖 Agent / editor / 插件宿主 (由门面装配, 不认识上层)"
	}
	return ""
}

// submodule 判断一个包是否属于运行时的子模块 (Agent, editor, 插件宿主): 子模块之间与内部的方向由各自的守卫
// 与架构文档 (@docs/architecture.md) 约束, R2-R4 对子模块同样生效.
func submodule(pkg string) bool {
	for _, p := range []string{"internal/agent", "internal/editor", "internal/plugin"} {
		if pkg == p || strings.HasPrefix(pkg, p+"/") {
			return true
		}
	}
	return false
}

// agentPersistence 判断一个包是否属于 Agent 的持久化层: store (含测试库辅助 store/storetest) 与 runstore.
func agentPersistence(pkg string) bool {
	return pkg == "internal/agent/store" || strings.HasPrefix(pkg, "internal/agent/store/") || pkg == "internal/agent/runstore"
}

// fileDeps 是一个源文件的包路径 (相对运行时目录, 门面记作 "runtime") 与 import 集合.
type fileDeps struct {
	pkg  string
	rel  string
	deps map[string]bool
}

func scan(t *testing.T, mod string) []fileDeps {
	t.Helper()
	var out []fileDeps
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
		f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(runtimeRoot, path)
		if err != nil {
			return err
		}
		pkg := filepath.ToSlash(filepath.Dir(rel))
		if pkg == "." {
			pkg = "runtime"
		}
		deps := map[string]bool{}
		for _, imp := range f.Imports {
			deps[strings.Trim(imp.Path.Value, `"`)] = true
		}
		out = append(out, fileDeps{pkg: pkg, rel: filepath.ToSlash(rel), deps: deps})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// modulePath 是运行时目录对应的 import 路径前缀 (以 / 结尾), 从 go.mod 读模块名, 不硬编码 —— 改名后规则不会静默失效.
func modulePath(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(runtimeRoot, "..", "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
			return f[1] + "/runtime/"
		}
	}
	t.Fatal("go.mod 缺少 module 行")
	return ""
}

func sortedKeys(m map[string]bool) []string {
	s := make([]string, 0, len(m))
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}

// databaseLibs 是数据库驱动, ORM, 查询构造器与迁移工具的 import 路径前缀 (按路径段匹配: "gorm.io" 含 "gorm.io/driver/postgres",
// "github.com/uptrace/bun" 不含 "github.com/uptrace/bunrouter"). 不枚举具体的库: 换一个驱动或 ORM (sqlx, lib/pq, go-sql-driver ...)
// 也过不了 MCP 的守卫, 新出现的库只要落在这些前缀下就同样被拦.
var databaseLibs = []string{
	"database/sql",
	"github.com/jackc",
	"github.com/lib/pq",
	"github.com/jmoiron/sqlx",
	"github.com/go-sql-driver",
	"github.com/mattn/go-sqlite3",
	"github.com/ncruces/go-sqlite3",
	"github.com/glebarez",
	"github.com/marcboeker/go-duckdb",
	"github.com/microsoft/go-mssqldb",
	"github.com/denisenkom/go-mssqldb",
	"github.com/sijms/go-ora",
	"modernc.org/sqlite",
	"gorm.io",
	"github.com/go-gorm",
	"github.com/jinzhu/gorm",
	"github.com/uptrace/bun",
	"github.com/go-pg",
	"entgo.io",
	"github.com/facebook/ent",
	"github.com/volatiletech/sqlboiler",
	"github.com/doug-martin/goqu",
	"github.com/Masterminds/squirrel",
	"github.com/pressly/goose",
	"github.com/golang-migrate",
	"github.com/redis/go-redis",
	"github.com/go-redis/redis",
	"github.com/gomodule/redigo",
	"go.mongodb.org/mongo-driver",
	"go.etcd.io/bbolt",
	"github.com/dgraph-io/badger",
}

// isDatabaseLib 判断一个 import 路径是不是数据库驱动或 ORM (落在 databaseLibs 的某个前缀之下).
func isDatabaseLib(dep string) bool {
	for _, p := range databaseLibs {
		if dep == p || strings.HasPrefix(dep, p+"/") {
			return true
		}
	}
	return false
}

// TestDatabaseLibPrefixes 守住 isDatabaseLib 本身: 常见的驱动与 ORM 都被拦, 无关的路径不被误伤 (规则写错了就是恒过或乱拦).
func TestDatabaseLibPrefixes(t *testing.T) {
	for _, dep := range []string{
		"database/sql", "database/sql/driver", "github.com/jackc/pgx/v5", "github.com/jackc/pgx/v5/stdlib", "github.com/jackc/pgconn",
		"github.com/lib/pq", "github.com/lib/pq/oid", "github.com/jmoiron/sqlx", "github.com/jmoiron/sqlx/types",
		"gorm.io/gorm", "gorm.io/driver/postgres", "github.com/go-sql-driver/mysql", "github.com/mattn/go-sqlite3", "modernc.org/sqlite",
		"github.com/uptrace/bun", "github.com/uptrace/bun/dialect/pgdialect", "github.com/go-pg/pg/v10", "entgo.io/ent",
		"github.com/pressly/goose/v3", "github.com/redis/go-redis/v9", "go.mongodb.org/mongo-driver/mongo",
	} {
		if !isDatabaseLib(dep) {
			t.Errorf("%s 应被当作数据库库拦下", dep)
		}
	}
	for _, dep := range []string{
		"net/http", "encoding/json", "database", "github.com/uptrace/bunrouter", "github.com/lib/pqx", "github.com/jmoiron/sqlxx",
		"gorm.io.evil/x", "github.com/ccobcode/ocellus/runtime/internal/agent/tool", "github.com/ccobcode/ocellus/runtime/internal/changes",
	} {
		if isDatabaseLib(dep) {
			t.Errorf("%s 不是数据库库, 不该被拦", dep)
		}
	}
}

// agentRules 是 Agent 模块内部的依赖方向 (见 @docs/architecture.md): 包 -> 允许依赖的内部包 (internal/agent 下的相对名).
// 没有登记的包默认不得依赖任何别的 Agent 模块内部包 (叶子).
var agentRules = map[string][]string{
	// 叶子词汇: 不认识任何别的包.
	"hook":     {},
	"session":  {"editor/layout"},
	"question": {},
	"role":     {},
	"secret":   {},
	"config":   {},
	// 工作空间的检查点 (影子 git 仓库): 只认识目录.
	"checkpoint": {},
	// 带期限的执行: 工具调用, hook 与 Automator 的规则和动作共用.
	"deadline": {},
	// loop 无状态, 不认识任何领域概念 (工作空间, 会话, Role, Automator).
	"loop": {"deadline"},
	// 交给模型的上下文标签的标准 XML 编码 (只认 encoding/xml).
	"ctxml": {},
	// 工具是无状态定义; 只认识它们要触达的执行环境 (editor 领域给的 Workspace 端口) 与工作空间目录的布局 (交给模型的图片与 PDF 冻结进 media/).
	// 文件工具的 Glob 与 Grep 经 editor 的版本库取忽略规则.
	"tool":     {"editor/workspace", "editor/layout"},
	"fstools":  {"tool", "editor/fsx", "editor/sandbox", "editor/workspace"},
	"webfetch": {"tool", "editor/layout", "editor/web"},
	"llm":      {"loop"},
	// 持久化只认识实体类型; 工作空间的执行环境覆盖 (workspace.EnvironmentOverride) 是设置的一部分, 按原样存取.
	"store": {"session", "config", "question", "editor/workspace"},
	// 测试库辅助: 只给测试文件用, 给各包建独立的测试库.
	"store/storetest": {},
	// Automator 一侧的持久化 (开关, 开关名下的会话, 发送记录, 定时) 建立在 store 的连接上; Harness 依赖不到它 —— "Harness 不感知 Automator"的编译期边界.
	"runstore": {"store"},
	// Harness: 运行时. 不感知 Automator, 插件宿主, 也不认识入口层.
	"harness": {"deadline", "hook", "loop", "role", "session", "skill", "store", "tool", "editor/fsx", "editor/sandbox", "editor/web", "editor/workspace", "checkpoint", "question", "memory", "ctxml"},
	// Automator 引擎只经 Harness API 与 hook 接触 Harness; 认 Role 的词汇 (BaseRole 的名字).
	"automator": {"deadline", "harness", "hook", "role", "session", "store", "runstore"},
	// Agent 给插件宿主的门面: Agent 读的目录与装配的来源 (插件宿主实现), 贡献的类型 (按 Agent 的 Role, Skill, 工具, Automator, hook 写),
	// 给插件的端口 Host 与它经 Automator 引擎的实现; 插件宿主加载清单时编译工具的入参 schema 用 loop 的那一份 (同模型调用工具之前的校验).
	"contrib": {"automator", "hook", "loop", "role", "session", "skill", "tool"},
	// 入口层.
	// 编辑 Skill 文件的接口经 editor 的文件访问层, 文件的错误沿用 editor 的错误表 (editor/api.FileErrors); 设置页经沙箱列本地镜像.
	"api": {"harness", "modelport", "mcpclient", "contrib", "skill", "session", "automator", "config", "question", "memory", "usage", "editor/fsx", "editor/api", "editor/sandbox"},
	// 用量服务: 按 Harness 的用量记录汇总报表.
	"usage":     {"session", "store"},
	"modelport": {"loop", "store", "secret", "llm"},
	// MCP 客户端: 外部 MCP 服务器的配置 (store, 凭据经 secret 加密) 与它们的工具 (tool); Harness 只经自己的 MCP 端口看到工具.
	// 环境变量的写法同沙箱 (sandbox.ParseEnv).
	"mcpclient": {"store", "secret", "tool", "config", "editor/layout", "editor/sandbox"},
	// Markdown 文件开头的 YAML frontmatter (Skill 与记忆的主题文件共用).
	"frontmatter": {},
	// 文件记忆: 只通过文件访问层管理索引和正文.
	"memory": {"editor/fsx", "editor/layout", "frontmatter"},
	// Skill: 无状态的手册, 用 frontmatter 读 SKILL.md; 全局一级的外部 Skill 的增删改经 editor 的文件访问层 (限定在 skills/ 里).
	"skill": {"frontmatter", "editor/fsx", "editor/layout"},
}

// TestAgentLayering 守住 Agent 模块内部的依赖方向: 依赖单向, 下层不感知上层.
func TestAgentLayering(t *testing.T) {
	mod := modulePath(t)
	seen := map[string]bool{}
	for _, f := range scan(t, mod) {
		switch {
		case f.pkg == "internal/agent":
			// 模块装配根: 允许认识所有 Agent 子包 (见 agentViolations).
		case strings.HasPrefix(f.pkg, "internal/agent/"):
			seen[strings.TrimPrefix(f.pkg, "internal/agent/")] = true
		default:
			continue
		}
		for _, msg := range agentViolations(f, mod) {
			t.Errorf("%s", msg)
		}
	}
	for name := range seen {
		if _, ok := agentRules[name]; !ok {
			t.Errorf("Agent 子包 %s 未在 agentRules 登记: 请声明它属于哪一层", name)
		}
	}
	// 防空转: 目录布局变了, 上面按路径前缀匹配的规则会悄悄变成恒过.
	if len(seen) < len(agentRules)/2 || !seen["harness"] {
		t.Fatalf("扫描到 %d 个 Agent 子包 (harness: %v): 扫描根或目录布局变了, 规则没有生效", len(seen), seen["harness"])
	}
}

// agentViolations 返回一个 Agent 模块源文件 (装配根 internal/agent 或它的子包) 违反的依赖规则 (空表示合规).
//
// 依据 @docs/architecture.md: 依赖方向是 Agent → 基础设施, 不是反过来. 这是 Agent 模块 (含装配根) 对运行时基础设施的唯一一张规则表:
//   - internal/event (领域事件), internal/changes (变更流), httpx, internal/backoff (退避), procenv (第三方进程的环境),
//     internal/clip (截断文字), internal/sqldb (库的打开方式与约束错误的判别) 与 internal/locale (界面语言) 整个模块都可以依赖;
//   - 其余 (home, clientscan, 门面) 整个模块一律不得依赖: internal/home 只管运行时目录本身与实例锁, Agent 模块的目录归它自己 (见 agent.ensureHome).
//
// Agent 子包之间的方向由 agentRules 管, 装配根认识所有子包. 基础设施不依赖 Agent 的方向由 TestLayering 的 R5 管, 不在这里.
func agentViolations(f fileDeps, mod string) []string {
	agent := mod + "internal/agent"
	root := f.pkg == "internal/agent"
	var name string
	switch {
	case root:
	case strings.HasPrefix(f.pkg, "internal/agent/"):
		name = strings.TrimPrefix(f.pkg, "internal/agent/")
	default:
		return nil
	}
	allowed := map[string]bool{}
	for _, a := range agentRules[name] {
		allowed[a] = true
	}
	var out []string
	for _, dep := range sortedKeys(f.deps) {
		if !strings.HasPrefix(dep, mod) && dep != strings.TrimSuffix(mod, "/") {
			continue
		}
		switch {
		case strings.HasPrefix(dep, agent+"/"):
			if !root && !allowed[strings.TrimPrefix(dep, agent+"/")] {
				out = append(out, f.rel+": agent/"+name+" 不得依赖 "+dep)
			}
		case dep == mod+"internal/editor", strings.HasPrefix(dep, mod+"internal/editor/"):
			// Agent → editor 是允许的方向 (见 @docs/architecture.md), 但子包要登记用到 editor 的哪个包.
			if !root && !allowed["editor/"+strings.TrimPrefix(dep, mod+"internal/editor/")] {
				out = append(out, f.rel+": agent/"+name+" 不得依赖 "+dep)
			}
		case dep == mod+"internal/plugin":
			// 插件宿主是 Agent 上面的模块 (见 @docs/architecture.md): 插件的贡献经 contrib 的端口进来.
			// 测试可以引它 (用真插件搭环境).
			if !strings.HasSuffix(f.rel, "_test.go") {
				out = append(out, f.rel+": agent/"+name+" 不得依赖插件宿主 "+dep+" (插件的贡献经 agent/contrib 的端口进来)")
			}
		case dep == mod+"internal/event", dep == mod+"internal/changes", dep == mod+"httpx", dep == mod+"internal/backoff", dep == mod+"procenv", dep == mod+"internal/clip", dep == mod+"internal/sqldb", dep == mod+"internal/locale":
		default:
			out = append(out, f.rel+": Agent 模块不得依赖运行时的 "+dep)
		}
	}
	return out
}

// TestAgentGuardCatchesForbiddenDeps 守住 agentViolations 本身 (规则写错了就是恒过或乱拦): home, clientscan 与门面对整个 Agent 模块
// (含装配根) 一律被拦下; 合规的依赖不被误伤.
// 基础设施不得依赖 Agent 模块 (R5) 也在这里确认一遍.
func TestAgentGuardCatchesForbiddenDeps(t *testing.T) {
	const mod = "github.com/ccobcode/ocellus/runtime/"
	file := func(pkg string, deps ...string) fileDeps {
		d := map[string]bool{}
		for _, dep := range deps {
			d[dep] = true
		}
		return fileDeps{pkg: pkg, rel: pkg + "/x.go", deps: d}
	}
	for _, c := range []struct {
		pkg, dep string
		ok       bool
	}{
		// 运行时目录的约定与路由测试的辅助不归 Agent 模块.
		{"internal/agent", "internal/home", false}, {"internal/agent/tool", "internal/home", false},
		{"internal/agent", "internal/clientscan", false},
		// 领域事件, 库的打开方式与界面语言整个模块 (含装配根) 都可以依赖.
		{"internal/agent", "internal/event", true}, {"internal/agent/automator", "internal/event", true},
		{"internal/agent/store", "internal/sqldb", true}, {"internal/agent/store/storetest", "internal/sqldb", true},
		{"internal/agent", "internal/sqldb", true}, {"internal/agent", "httpx", true}, {"internal/agent", "procenv", true},
		{"internal/agent", "internal/locale", true}, {"internal/agent/contrib", "internal/locale", true},
		// 插件宿主在 Agent 上面: Agent 的包 (装配根与入口层也一样) 都不引它.
		{"internal/agent", "internal/plugin", false}, {"internal/agent/api", "internal/plugin", false}, {"internal/agent/harness", "internal/plugin", false},
		// Agent 子包之间: 装配根认识所有子包; 子包不得依赖装配根.
		{"internal/agent", "internal/agent/harness", true}, {"internal/agent", "internal/agent/role", true},
		{"internal/agent/harness", "internal/agent", false},
		// 其它子包之间的方向按 agentRules.
		{"internal/agent/harness", "internal/agent/store", true}, {"internal/agent/harness", "internal/agent/automator", false},
	} {
		got := agentViolations(file(c.pkg, mod+c.dep), mod)
		if c.ok != (len(got) == 0) {
			t.Errorf("%s 依赖 %s: 合规 = %v, 违规 %v", c.pkg, c.dep, c.ok, got)
		}
	}
	if v := agentViolations(file("internal/agent", strings.TrimSuffix(mod, "/")), mod); len(v) != 1 {
		t.Errorf("Agent 模块不得依赖门面: %v", v)
	}
	if v := agentViolations(file("internal/agent/harness", "context", "net/http", "github.com/google/jsonschema-go/jsonschema"), mod); len(v) != 0 {
		t.Errorf("标准库与第三方库不该被拦: %v", v)
	}
	if v := agentViolations(file("internal/editor/workspace", mod+"internal/locale"), mod); len(v) != 0 {
		t.Errorf("Agent 的规则不管别的模块: %v", v)
	}
	// 一个文件有多条违规, 每条都报.
	if v := agentViolations(file("internal/agent/harness", mod+"internal/home", mod+"internal/clientscan", mod+"internal/agent/automator"), mod); len(v) != 3 {
		t.Errorf("三条违规都要报: %v", v)
	}
	// 反方向 (R5): 基础设施不得依赖 Agent 模块; 门面装配它是允许的.
	for _, pkg := range []string{"internal/event", "internal/changes", "internal/home"} {
		for _, dep := range []string{"internal/agent", "internal/agent/harness"} {
			if violation(pkg, mod+dep, mod) == "" {
				t.Errorf("%s 依赖 %s 应被 TestLayering 的规则拦下", pkg, dep)
			}
		}
	}
	if violation("runtime", mod+"internal/agent", mod) != "" {
		t.Error("门面装配 Agent 模块是允许的")
	}
	// 子模块之间的方向归各自的守卫; 子模块同样不得引数据库库 (持久化层除外), 不得反向依赖父包与运行时入口.
	for _, c := range []struct {
		pkg, dep string
		ok       bool
	}{
		{"internal/agent/harness", mod + "internal/editor/workspace", true},
		{"internal/agent/store", "github.com/jackc/pgx/v5", true}, {"internal/agent/store/storetest", "github.com/jackc/pgx/v5", true},
		{"internal/agent/runstore", "database/sql", true}, {"internal/agent", "database/sql", true},
		{"internal/agent", "github.com/jackc/pgx/v5", false}, {"internal/agent/harness", "database/sql", false},
		{"internal/agent/api", "github.com/pressly/goose/v3", false}, {"internal/editor/api", "database/sql", false},
		{"internal/plugin", "github.com/jackc/pgx/v5", false},
		{"internal/editor/api", mod + "internal/editor", false}, {"internal/plugin", strings.TrimSuffix(mod, "/"), false},
		{"internal/editor/remote", mod + "workspace", false},
	} {
		if ok := violation(c.pkg, c.dep, mod) == ""; ok != c.ok {
			t.Errorf("%s 依赖 %s: 合规 = %v, want %v", c.pkg, c.dep, ok, c.ok)
		}
	}
}

// scanGo 解析目录下的非测试 Go 源文件, 返回扫描的文件数 (调用方据此防"空转": 目录布局变了, 守卫不能悄悄变成恒过).
func scanGo(t *testing.T, dir string, visit func(name string, f *ast.File)) int {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		n++
		visit(e.Name(), f)
	}
	return n
}
