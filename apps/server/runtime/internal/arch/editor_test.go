package arch

import (
	"strings"
	"testing"
)

// editorRules 是 editor 领域内部的依赖方向 (见 @docs/architecture.md): 包 -> 允许依赖的 editor 包 (internal/editor 下的相对名).
// 没有登记的包默认是叶子. editor 不认识 Agent 模块: 智能体在工作空间里干活要经 editor 的端口, 反过来不行.
var editorRules = map[string][]string{
	// 文件系统与网页抓取是叶子; 执行环境按工作空间目录的布局挂载 (检查点只读, 容器的 ~/.ocellus); 版本库的 git 在执行环境里跑.
	"fsx":     {},
	"web":     {},
	"sandbox": {"layout"},
	"gitx":    {"sandbox"},
	// 沙箱模式下文件操作与网页抓取转进容器 (宿主机这一边的客户端, 容器里的小程序执行同一份 fsx 与 web).
	"remote": {"fsx", "web"},
	// 工作空间目录的约定 (运行时目录下的根与里面的布局) 是叶子: 沙箱按它挂载, Agent 模块的包按它找自己在工作空间目录里的位置.
	"layout": {},
	// 工作空间: 目录, 沙箱与终端, 给 Agent 模块的 Workspace 端口 (文件与抓取按模式经本机或 remote).
	"workspace": {"fsx", "sandbox", "layout", "remote", "web"},
	// 入口层.
	"api": {"fsx", "gitx", "sandbox", "workspace"},
	// 根包是装配: 目录与执行环境的读写, 接口.
	".": {"api", "gitx", "sandbox", "workspace"},
}

// TestEditorLayering 守住 editor 领域的依赖方向: 不依赖 Agent 模块与 MCP, 对运行时只认识事件总线, 变更流, 共用的响应写法,
// 截断文字的写法, 第三方进程的环境 (procenv) 与 Docker socket 的查找 (dockersock).
func TestEditorLayering(t *testing.T) {
	mod := modulePath(t)
	seen := map[string]bool{}
	for _, f := range scan(t, mod) {
		if f.pkg != "internal/editor" && !strings.HasPrefix(f.pkg, "internal/editor/") {
			continue
		}
		seen[editorName(f.pkg)] = true
		for _, msg := range editorViolations(f, mod) {
			t.Errorf("%s", msg)
		}
	}
	for name := range seen {
		if _, ok := editorRules[name]; !ok {
			t.Errorf("editor 子包 %s 未在 editorRules 登记: 请声明它属于哪一层", name)
		}
	}
	if !seen["fsx"] || !seen["api"] {
		t.Fatalf("扫描到的 editor 子包 %v: 扫描根或目录布局变了, 规则没有生效", sortedKeys(seen))
	}
}

// editorName 是 editor 的包在 editorRules 里的名字: 子包是相对名, 根包是 ".".
func editorName(pkg string) string {
	if pkg == "internal/editor" {
		return "."
	}
	return strings.TrimPrefix(pkg, "internal/editor/")
}

// editorViolations 返回一个 editor 源文件违反的依赖规则 (空表示合规).
func editorViolations(f fileDeps, mod string) []string {
	name := editorName(f.pkg)
	allowed := map[string]bool{}
	for _, a := range editorRules[name] {
		allowed[a] = true
	}
	var out []string
	for _, dep := range sortedKeys(f.deps) {
		if !strings.HasPrefix(dep, mod) && dep != strings.TrimSuffix(mod, "/") {
			continue
		}
		switch in := strings.TrimPrefix(dep, mod); {
		case in == "internal/editor", strings.HasPrefix(in, "internal/editor/"):
			if !allowed[editorName(in)] {
				out = append(out, f.rel+": editor/"+name+" 不得依赖 "+dep)
			}
		case in == "internal/event", in == "internal/changes", in == "httpx", in == "internal/clip", in == "procenv", in == "dockersock":
		default:
			out = append(out, f.rel+": editor 不得依赖 "+dep+" (不认识 Agent 模块, MCP 与内核的其余部分)")
		}
	}
	return out
}

// TestEditorGuardCatchesForbiddenDeps 守住 editorViolations 本身: 依赖 Agent 模块与内核被拦下, 合规的不被误伤.
func TestEditorGuardCatchesForbiddenDeps(t *testing.T) {
	const mod = "github.com/ccobcode/ocellus/runtime/"
	for _, c := range []struct {
		pkg, dep string
		ok       bool
	}{
		{"internal/editor/workspace", "internal/editor/fsx", true},
		{"internal/editor/api", "httpx", true},
		{"internal/editor/workspace", "internal/home", false},
		{"internal/editor/fsx", "internal/editor/sandbox", false},
		{"internal/editor/workspace", "internal/agent/tool", false},
		{"internal/editor/api", "internal/agent/config", false},
		{"internal/editor/api", "internal/service", false},
		{"internal/editor/someNewPackage", "internal/editor/fsx", false},
		{"internal/editor/sandbox", "procenv", true},
		{"internal/editor/sandbox", "dockersock", true},
		{"internal/editor/remote", "workspace", false},
		{"internal/editor/api", "internal/sqldb", false},
	} {
		got := editorViolations(fileDeps{pkg: c.pkg, rel: c.pkg + "/x.go", deps: map[string]bool{mod + c.dep: true}}, mod)
		if c.ok != (len(got) == 0) {
			t.Errorf("%s 依赖 %s: 合规 = %v, 违规 %v", c.pkg, c.dep, c.ok, got)
		}
	}
	if v := editorViolations(fileDeps{pkg: "internal/editor/api", rel: "internal/editor/api/x.go", deps: map[string]bool{strings.TrimSuffix(mod, "/"): true}}, mod); len(v) != 1 {
		t.Errorf("editor 不得依赖门面: %v", v)
	}
}
