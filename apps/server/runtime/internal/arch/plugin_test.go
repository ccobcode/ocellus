package arch

import (
	"strings"
	"testing"
)

// pluginAllowed 是插件宿主 (internal/plugin) 可以依赖的包 (见 @docs/architecture.md): 只有 Agent 给插件的门面 internal/agent/contrib
// (贡献的类型, 目录与来源, 给插件的端口 Host, 装配要用的 Agent 类型), 第三方进程的环境与响应的写法 (httpx), 库的打开方式与迁移
// (sqldb: 声明了迁移的插件在宿主的库里的 schema); 不深引 Agent 的别的包, 不认识 editor, Agent 模块的装配根, 入口层与运行时.
var pluginAllowed = map[string]bool{
	"internal/agent/contrib": true,
	"procenv":                true,
	"httpx":                  true,
	"internal/sqldb":         true,
}

// TestPluginLayering 守住插件宿主的依赖方向 (测试文件不算: 测试里可以用 Harness 与存储搭环境).
func TestPluginLayering(t *testing.T) {
	mod := modulePath(t)
	seen := false
	for _, f := range scan(t, mod) {
		if f.pkg != "internal/plugin" || strings.HasSuffix(f.rel, "_test.go") {
			continue
		}
		seen = true
		for _, msg := range pluginViolations(f, mod) {
			t.Errorf("%s", msg)
		}
	}
	if !seen {
		t.Fatal("没有扫到 internal/plugin: 目录布局变了, 规则没有生效")
	}
}

// pluginViolations 返回插件宿主的一个源文件对运行时 (门面与它的全部包) 的越界依赖 (空表示合规).
func pluginViolations(f fileDeps, mod string) []string {
	var out []string
	for _, dep := range sortedKeys(f.deps) {
		if !strings.HasPrefix(dep, mod) && dep != strings.TrimSuffix(mod, "/") {
			continue
		}
		if in := strings.TrimPrefix(dep, mod); in != "internal/plugin" && !pluginAllowed[in] {
			out = append(out, f.rel+": 插件宿主不得依赖 "+dep)
		}
	}
	return out
}

// TestPluginGuardCatchesForbiddenDeps 守住 pluginViolations 本身: 运行时的入口, 叶子与 Agent 的深层包都被拦下, 登记过的不被误伤.
func TestPluginGuardCatchesForbiddenDeps(t *testing.T) {
	const mod = "github.com/ccobcode/ocellus/runtime/"
	for _, c := range []struct {
		dep string
		ok  bool
	}{
		{mod + "internal/agent/contrib", true}, {mod + "httpx", true}, {mod + "procenv", true}, {mod + "internal/sqldb", true},
		{"net/http", true}, {"github.com/google/jsonschema-go/jsonschema", true},
		{mod + "internal/agent/harness", false}, {mod + "internal/editor/fsx", false}, {mod + "dockersock", false},
		{mod + "workspace", false}, {strings.TrimSuffix(mod, "/"), false},
	} {
		got := pluginViolations(fileDeps{pkg: "internal/plugin", rel: "internal/plugin/x.go", deps: map[string]bool{c.dep: true}}, mod)
		if c.ok != (len(got) == 0) {
			t.Errorf("插件宿主依赖 %s: 合规 = %v, 违规 %v", c.dep, c.ok, got)
		}
	}
}
