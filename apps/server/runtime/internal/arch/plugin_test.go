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
		for dep := range f.deps {
			in := strings.TrimPrefix(dep, mod)
			if in == dep || (!strings.HasPrefix(in, "internal/") && !strings.HasPrefix(in, "cmd/")) || in == "internal/plugin" {
				continue
			}
			if !pluginAllowed[in] {
				t.Errorf("%s: 插件宿主不得依赖 %s", f.rel, dep)
			}
		}
	}
	if !seen {
		t.Fatal("没有扫到 internal/plugin: 目录布局变了, 规则没有生效")
	}
}
