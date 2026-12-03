package arch

import (
	"go/ast"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 一张 Agent 表一个主人 (@docs/architecture.md): 只有主人的包在 SQL 里写这张表, 别的包要用它的数据经主人的方法 (store 是 Harness 的持久化,
// runstore 是 Automator 的). 迁移都在 store 里 (建表方不等于主人). 原始查询方法本身只给 store 与 runstore
// (见 TestRawStoreQueriesOnlyInStoreAndRunstore); 这里守着它们各自只写自己的表.
var tableOwners = map[string]string{
	// Harness 的持久化
	"agent_sessions": "store", "agent_rounds": "store", "agent_messages": "store", "agent_inputs": "store", "agent_steps": "store",
	"agent_checkpoints": "store", "agent_shells": "store", "agent_schedules": "store", "agent_events": "store",
	"agent_user_questions": "store", "agent_usage": "store", "agent_tool_calls": "store", "agent_failed_requests": "store",
	"agent_bug_reports": "store", "agent_settings": "store", "agent_preferences": "store", "agent_providers": "store",
	"agent_mcp_servers": "store", "agent_workspaces": "store",
	"agent_artifacts": "store",
	// Automator 一侧 (多 Teams 实例与归属)
	"agent_teams": "runstore", "agent_team_sessions": "runstore", "agent_team_sends": "runstore", "agent_timers": "runstore",
}

// notTables 是 Agent 源码字符串里以 agent_ 开头却不是 (现存的) 表的字: goose 的版本表.
var notTables = map[string]bool{"agent_goose_version": true}

// 迁移建出的每张 Agent 表都登记了主人, 登记的都是现存的表.
func TestEveryAgentTableHasOneOwner(t *testing.T) {
	tables := migrationTables(t, agentMigrationsDir)
	for _, name := range sortedNames(tables) {
		if tableOwners[name] == "" {
			t.Errorf("Agent 表 %s 没有登记主人 (tableOwners)", name)
		}
	}
	for name := range tableOwners {
		if !tables[name] {
			t.Errorf("tableOwners 登记了迁移里没有的表 %s", name)
		}
	}
}

// Agent 模块的每个包 (测试文件不算) 的字符串字面量里只出现自己是主人的表.
func TestOnlyTheOwnerNamesATableInItsSQL(t *testing.T) {
	root := filepath.Join("..", "agent")
	scanned := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "/migrations/") {
			return nil
		}
		pkg, _ := filepath.Rel(root, filepath.Dir(path))
		scanGoFile(t, filepath.Dir(path), filepath.Base(path), func(name string, f *ast.File) {
			scanned++
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				for _, tbl := range agentTableTokens(lit.Value) {
					if owner := tableOwners[tbl]; owner != pkg && !notTables[tbl] {
						t.Errorf("agent/%s/%s: 表 %s 归 %s, 这个包不写它的 SQL (经主人的方法)", pkg, name, tbl, owner)
					}
				}
				return true
			})
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if scanned < 100 {
		t.Fatalf("只扫到 %d 个 Agent 源文件: 扫描根或目录布局变了", scanned)
	}
}
