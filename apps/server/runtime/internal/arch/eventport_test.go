package arch

import (
	"go/ast"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// 领域事件的端口 (@docs/architecture.md): 领域事件的接口与内核自己的事件 (如工作空间删除), 用到事件的一方只依赖这个端口.
// 守卫: 基础设施不依赖 Agent (见 TestLayering 的 R5), 事件端口 (internal/event) 不依赖任何内部包; Agent 模块 (含装配根) 对基础设施的依赖
// 由 agentViolations 的规则表管.

func TestEventPortDependsOnNoInternalPackage(t *testing.T) {
	mod := modulePath(t)
	n := 0
	for _, f := range scan(t, mod) {
		if f.pkg != "internal/event" {
			continue
		}
		n++
		for dep := range f.deps {
			if strings.HasPrefix(dep, mod) {
				t.Errorf("%s: 事件端口不得依赖内部包 %s (上层依赖它的端口)", f.rel, dep)
			}
		}
	}
	if n == 0 {
		t.Fatal("没扫到 internal/event: 扫描根或目录布局变了")
	}
}

var createTableRe = regexp.MustCompile(`(?im)^\s*CREATE\s+TABLE\s+(?:IF\s+NOT\s+EXISTS\s+)?(?:public\.)?"?([a-z_][a-z0-9_]*)`)
var renameTableRe = regexp.MustCompile(`(?im)^\s*ALTER\s+TABLE\s+(?:ONLY\s+)?(?:public\.)?"?([a-z_][a-z0-9_]*)"?\s+RENAME\s+TO\s+"?([a-z_][a-z0-9_]*)`)

// dropTableRe 找 DROP TABLE 语句里的表名列表 (到分号为止, 可以一次删几张).
var dropTableRe = regexp.MustCompile(`(?im)^\s*DROP\s+TABLE\s+(?:IF\s+EXISTS\s+)?([^;]+)`)

// droppedTables 拆出一条 DROP TABLE 的表名: 逗号分开, 去掉 schema, 引号与末尾的 CASCADE/RESTRICT.
func droppedTables(list string) []string {
	var out []string
	for _, name := range strings.Split(list, ",") {
		name = strings.Fields(strings.TrimSpace(name) + " ")[0]
		out = append(out, strings.Trim(strings.TrimPrefix(name, "public."), `"`))
	}
	return out
}

// upSection 取迁移里 "+goose Down" 之前的部分: Down 是把 Up 倒回去, 算进去会把改名又改回旧名字.
func upSection(sql string) string {
	if i := strings.Index(sql, "-- +goose Down"); i >= 0 {
		return sql[:i]
	}
	return sql
}

// tablesAfter 按迁移里语句的先后读出现存的表名: CREATE TABLE 加进来, ALTER TABLE ... RENAME TO 换名字, DROP TABLE 去掉.
func tablesAfter(sql string, out map[string]bool) {
	up := upSection(sql)
	type step struct {
		at    int
		apply func()
	}
	var steps []step
	for _, m := range createTableRe.FindAllStringSubmatchIndex(up, -1) {
		name := up[m[2]:m[3]]
		steps = append(steps, step{m[0], func() { out[name] = true }})
	}
	for _, m := range renameTableRe.FindAllStringSubmatchIndex(up, -1) {
		from, to := up[m[2]:m[3]], up[m[4]:m[5]]
		steps = append(steps, step{m[0], func() { delete(out, from); out[to] = true }})
	}
	for _, m := range dropTableRe.FindAllStringSubmatchIndex(up, -1) {
		names := droppedTables(up[m[2]:m[3]])
		steps = append(steps, step{m[0], func() {
			for _, name := range names {
				delete(out, name)
			}
		}})
	}
	sort.Slice(steps, func(i, j int) bool { return steps[i].at < steps[j].at })
	for _, s := range steps {
		s.apply()
	}
}

// migrationTables 读一个目录下的迁移 (*.sql) 走完之后现存的表名.
func migrationTables(t *testing.T, dir string) map[string]bool {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("没找到迁移 %s: %v", dir, err)
	}
	out := map[string]bool{}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		tablesAfter(string(b), out)
	}
	return out
}

// scanGoFile 解析单个文件 (scanGo 的单文件版, 复用同一套解析).
func scanGoFile(t *testing.T, dir, file string, visit func(name string, f *ast.File)) {
	t.Helper()
	found := false
	scanGo(t, dir, func(name string, f *ast.File) {
		if name == file {
			found = true
			visit(name, f)
		}
	})
	if !found {
		t.Fatalf("没找到 %s/%s", dir, file)
	}
}
