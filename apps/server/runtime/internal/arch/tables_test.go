package arch

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// 表的归属 (@docs/architecture.md): 运行时的表都以 `agent_` 开头, 建在运行时自己的 schema 里; 宿主的表在别的 schema, 两边没有跨模块外键.
// 表名一律从迁移里读 (migrationTables), 不枚举.

const (
	agentPrefix        = "agent_"
	agentMigrationsDir = "../agent/store/migrations"
)

// referencesRe 找迁移里外键指向的表: `REFERENCES tbl (col)`.
var referencesRe = regexp.MustCompile(`(?i)\bREFERENCES\s+(?:public\.)?"?([a-z_][a-z0-9_]*)`)

func referencedTables(sql string) []string {
	var out []string
	for _, m := range referencesRe.FindAllStringSubmatch(sql, -1) {
		out = append(out, m[1])
	}
	return out
}

// agentTableTokenRe 找字符串里以 agent_ 开头的单词 (表名的写法: FROM agent_x, schema.agent_x, "agent_x" ...).
var agentTableTokenRe = regexp.MustCompile(`\bagent_[a-z0-9_]+\b`)

// notAgentTables 是内核源码字符串里以 agent_ 开头却不是表名的字: Claude Code 的 hook 输入字段 agent_type (Role) 与 agent_id (子会话).
var notAgentTables = map[string]bool{"agent_type": true, "agent_id": true}

// agentTableTokens 返回字符串字面量里的 agent_ 开头的表名 (放过 notAgentTables).
func agentTableTokens(lit string) []string {
	var out []string
	for _, m := range agentTableTokenRe.FindAllString(lit, -1) {
		if !notAgentTables[m] {
			out = append(out, m)
		}
	}
	return out
}

func sortedNames(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Agent 迁移里的每张表都以 agent_ 开头: 不会把不带前缀的表建进 Agent 的迁移 (那样表归谁就看不出来了).
func TestEveryAgentMigrationTableHasTheAgentPrefix(t *testing.T) {
	tables := migrationTables(t, agentMigrationsDir)
	if !tables["agent_sessions"] || !tables["agent_events"] {
		t.Fatalf("Agent 表名没读全 (agent_sessions, agent_events 应在): %v", sortedNames(tables))
	}
	for _, name := range sortedNames(tables) {
		if !strings.HasPrefix(name, agentPrefix) {
			t.Errorf("Agent 迁移建了不带 %s 前缀的表 %q", agentPrefix, name)
		}
	}
}

// Agent 迁移里的外键只指向 agent_ 开头的表: 没有跨模块外键 (宿主删工作空间不能被 Agent 的表拦住, 反过来也一样).
func TestAgentMigrationsReferenceOnlyAgentTables(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(agentMigrationsDir, "*.sql"))
	if err != nil || len(files) == 0 {
		t.Fatalf("没找到 Agent 迁移: %v", err)
	}
	refs := 0
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, target := range referencedTables(string(b)) {
			refs++
			if !strings.HasPrefix(target, agentPrefix) {
				t.Errorf("%s: 外键指向了 %q, 不是 Agent 的表 (没有跨模块外键)", filepath.Base(f), target)
			}
		}
	}
	if refs == 0 {
		t.Fatal("Agent 迁移里一条 REFERENCES 都没读到: 读法失效了")
	}
}

// 守卫本身: 各种写法都被认出, agent_type 与别的无关字不被误伤.
func TestTableOwnershipDetection(t *testing.T) {
	for _, lit := range []string{`"SELECT * FROM agent_sessions"`, `"SELECT * FROM public.agent_events"`, `"TRUNCATE agent_inputs"`, `"agent_runs"`, `"select 1 from \"agent_steps\" s"`} {
		if len(agentTableTokens(lit)) != 1 {
			t.Errorf("应当认出: %s", lit)
		}
	}
	for _, lit := range []string{`"agent_type"`, `"json:\"agent_type\""`, `"User-Agent"`, `"agentmod"`, `"my_agent_x"`} {
		if toks := agentTableTokens(lit); len(toks) != 0 {
			t.Errorf("不该误伤: %s -> %v", lit, toks)
		}
	}
	if got := referencedTables("a_id BIGINT REFERENCES agent_sessions (id), b BIGINT references public.workspaces(id), c int REFERENCES \"workspace_keys\"(id)"); strings.Join(got, ",") != "agent_sessions,workspaces,workspace_keys" {
		t.Errorf("外键目标: %v", got)
	}
	// 改名: 按迁移先后读, 新名字在集合里, 旧名字不在; Down 部分 (把改名倒回去) 不算.
	renamed := map[string]bool{}
	tablesAfter("CREATE TABLE web_old (\n);\nALTER TABLE web_old RENAME TO web_new;\n-- +goose Down\nALTER TABLE web_new RENAME TO web_old;", renamed)
	if !renamed["web_new"] || renamed["web_old"] || len(renamed) != 1 {
		t.Errorf("改名之后的表名: %v", renamed)
	}
	// 删表: 一次删几张, 带 IF EXISTS, schema, 引号与 CASCADE 的都去掉; 按语句先后, 删了再建的还在; Down 部分不算.
	dropped := map[string]bool{"a_x": true, "b_y": true, "c_z": true, "d_w": true}
	tablesAfter("DROP TABLE IF EXISTS a_x, public.b_y CASCADE;\nDROP TABLE \"c_z\";\nDROP TABLE d_w;\nCREATE TABLE d_w (\n);\n-- +goose Down\nDROP TABLE d_w;", dropped)
	if !dropped["d_w"] || len(dropped) != 1 {
		t.Errorf("删表之后的表名: %v", dropped)
	}
	if got := createTableRe.FindAllStringSubmatch("CREATE TABLE IF NOT EXISTS public.agent_x (\n)\n  create table workspace_keys (", -1); len(got) != 2 || got[0][1] != "agent_x" || got[1][1] != "workspace_keys" {
		t.Errorf("建表名: %v", got)
	}
}

// migrationNumberProblems 列出 names 里认不出编号的 .sql 文件, 多出来的基线, 与编号不比基线 (NNNNN_init.sql, 编号是压平时链上的最新版本) 大的迁移.
func migrationNumberProblems(names []string) []string {
	var out []string
	baseline, baselineNum := "", 0
	nums := map[string]int{}
	for _, name := range names {
		if !strings.HasSuffix(name, ".sql") {
			continue
		}
		num, _, ok := strings.Cut(name, "_")
		v, err := strconv.Atoi(num)
		switch {
		case !ok || err != nil:
			out = append(out, name+": 文件名不是 <编号>_<名字>.sql")
		case strings.HasSuffix(name, "_init.sql") && baseline != "":
			out = append(out, name+": 已有基线 "+baseline)
		case strings.HasSuffix(name, "_init.sql"):
			baseline, baselineNum = name, v
		default:
			nums[name] = v
		}
	}
	if baseline == "" {
		return append(out, "没有基线 NNNNN_init.sql")
	}
	for _, name := range names {
		if v, ok := nums[name]; ok && v <= baselineNum {
			out = append(out, name+": 编号要比基线 "+baseline+" 大")
		}
	}
	return out
}

// 迁移链从压平的基线建起, 之后的迁移编号都比它大, 文件名必须可识别.
func TestNewMigrationsNumberAboveTheFlattenedBaseline(t *testing.T) {
	entries, err := os.ReadDir(agentMigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	for _, p := range migrationNumberProblems(names) {
		t.Errorf("%s/%s", agentMigrationsDir, p)
	}
	got := migrationNumberProblems([]string{"00005_init.sql", "00004_add.sql", "00006_add.sql", "x.sql", "README.md"})
	if len(got) != 2 || !strings.HasPrefix(got[0], "x.sql") || !strings.HasPrefix(got[1], "00004_add.sql") {
		t.Errorf("守卫没认出编号不比基线大的与认不出编号的迁移: %v", got)
	}
	if got := migrationNumberProblems([]string{"00002_add.sql"}); len(got) != 1 {
		t.Errorf("守卫没认出缺基线: %v", got)
	}
}
