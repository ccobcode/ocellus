package arch

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 子会话相关的名字不用 Claude Code 的 subagent (@docs/runtime/harness.md, @docs/runtime/roles.md): 派生工具叫 SessionSpawn, 参数叫 role.
// subagent 只出现在 Claude Code 的契约名里: hook 事件 SubagentStart / SubagentStop, hook 输入 background_tasks 的 type "subagent".
// Go, SQL, TS 里别处不得出现 subagent (subagent_type 也不行), 也不得有指子会话的 `Agent`
// (工具名, `Agent(a, b)` 的写法, "Agent 调用" 这类说法) —— 除了解释差异的注释块 (整块注释里有 "与 Claude Code 的差异" 这句话, 块里每一行都放行).
//
// `agent_type` (它指 Role, 沿用 Claude Code 的字段名), 内置助手的名字 Agent (Role `agent`, 默认显示名 "Agent") 与 "Agent 模块"
// 都不是子会话的意思, 不在禁止之列: Agent 只在工具名的写法里拦.

var forbiddenNames = []struct {
	re  *regexp.Regexp
	why string
	// contract 报告命中处是不是 Claude Code 的契约名 (见 claudeCodeContract).
	contract func(line string, at int) bool
}{
	{re: regexp.MustCompile(`(?i)subagent`), why: "子会话的名字不用 subagent (只有 Claude Code 的契约名 SubagentStart, SubagentStop 与 background_tasks 的 \"subagent\"), 派生工具的参数是 role",
		contract: claudeCodeContract},
	// 工具名在代码里的写法: 工具定义 Name: "Agent", case 与比较里的 "Agent" / 'Agent' (TS 的 case 'Agent':, name === 'Agent'),
	// 反引号括起的 `Agent`, 或带限定的 Agent(a, b). 别处的 "Agent" 字面量是内置助手的名字, 不拦.
	{re: regexp.MustCompile(`\bName:\s*["']Agent["']|(case\s+|==\s*)["'` + "`" + `]Agent["'` + "`" + `]|` + "`Agent`" + `|\bAgent\(`),
		why: "派生子会话的工具叫 SessionSpawn (Role 的 tools 写 SessionSpawn 或 SessionSpawn(a, b)), 不再叫 Agent"},
	{re: regexp.MustCompile(`Agent 调用|Agent 工具|Agent 卡|Agent/`), why: "说派生子会话的工具, 写 SessionSpawn"},
}

// 领域词汇见 @docs/glossary.md: 下面这些名字不得出现在 Go, SQL, TS 里.
var oldDomainNames = regexp.MustCompile(`web_propert|WebPropert|webPropert|web-propert|audit_reports?\b|AuditReport|audit_facts?\b|AuditFact|evidence_snapshot|EvidenceSnapshot|` +
	`search_observations|ObservationSearch|ServiceReport|HostReport|SiteUntestedList|` +
	`ReleaseAsset|AssetRelease|release_project_asset|api_tokens|APIToken|\bruns_started\b|\bruns_done\b|RunsStarted|RunsDone|RunTimeout`)

func oldDomainNameViolations(src string) []string {
	var out []string
	for i, line := range strings.Split(src, "\n") {
		if m := oldDomainNames.FindString(line); m != "" {
			out = append(out, fmt.Sprintf("%d: 出现 %q: 见 @docs/glossary.md 的词汇表", i+1, m))
		}
	}
	return out
}

// round 只指一轮, turn 只指轮次 (@docs/glossary.md): 并发的是轮 (MaxConcurrentRounds), 开一轮是 newRound; Spawn 只指派生子会话,
// 建顶层会话叫 CreateSession. 下面这几个叫法不得出现 (maxTurns / MaxTurns 指轮次上限, 不在禁止之列).
var oldRoundNames = regexp.MustCompile(`ConcurrentTurns|CONCURRENT_TURNS|newTurn|runTurn|resumeTurn|BeginTurn|\bEndTurn\b|\bTurnEnd\b|cancelTurn|[Tt]urnSeq|turn_seq|\.Spawn\(`)

func oldRoundNameViolations(src string) []string {
	var out []string
	for i, line := range strings.Split(src, "\n") {
		if m := oldRoundNames.FindString(line); m != "" {
			out = append(out, fmt.Sprintf("%d: 出现 %q: 并发的是轮 (MaxConcurrentRounds / newRound); 建顶层会话叫 CreateSession, Spawn 只指派生子会话", i+1, m))
		}
	}
	return out
}

// 界面与文档的生硬说法 (直译代码概念或英文): turn 叫轮次, 不叫模型往返; Skill 与工具被哪些 Role 用到叫引用角色;
// developer 消息不叫 developer role (会和产品里的 Role 混淆).
var oldCopyPhrases = regexp.MustCompile(`模型往返|看得到它的|没有Role看得到|提供它的Role|developer role`)

func oldCopyViolations(src string) []string {
	var out []string
	for i, line := range strings.Split(src, "\n") {
		if m := oldCopyPhrases.FindString(line); m != "" {
			out = append(out, fmt.Sprintf("%d: 出现 %q: turn 叫轮次, 用到 Skill 或工具的 Role 叫引用角色, developer 消息不叫 developer role", i+1, m))
		}
	}
	return out
}

// differenceNote 是允许提到禁用名字的注释块: 解释与 Claude Code 的差异的那一块 (整块注释里有这句话, 块里每一行都放行).
// 不是注释的行, 和别的提到 Claude Code 的注释, 都不放行.
const differenceNote = "与 Claude Code 的差异"

// commentLines 标出哪些行是注释: 以 // , -- , {/* 开头的, 以及 /* 开头到 */ 为止的整个块 (块里的行可以不以 * 开头, 也可以以 * 开头).
// 不以 /* 开头的行里的 * 不算 (`*p = "subagent_type"` 是代码, 要拦).
func commentLines(lines []string) []bool {
	out := make([]bool, len(lines))
	inBlock := false
	for i, line := range lines {
		t := strings.TrimSpace(line)
		switch {
		case inBlock:
			out[i] = true
			if strings.Contains(t, "*/") {
				inBlock = false
			}
		case strings.HasPrefix(t, "//") || strings.HasPrefix(t, "--"):
			out[i] = true
		case strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "{/*"):
			out[i] = true
			inBlock = !strings.Contains(t[2:], "*/")
		}
	}
	return out
}

// violationsIn 找出一份源码里用到禁用名字的地方 ("行号: 命中的文字: 原因").
func violationsIn(src string) []string {
	lines := strings.Split(src, "\n")
	comment := commentLines(lines)
	exempt := make([]bool, len(lines))
	for i := 0; i < len(lines); {
		if !comment[i] {
			i++
			continue
		}
		j, hasNote := i, false
		for j < len(lines) && comment[j] {
			hasNote = hasNote || strings.Contains(lines[j], differenceNote)
			j++
		}
		if hasNote {
			for k := i; k < j; k++ {
				exempt[k] = true
			}
		}
		i = j
	}
	var out []string
	for i, line := range lines {
		if exempt[i] {
			continue
		}
		for _, f := range forbiddenNames {
			for _, loc := range f.re.FindAllStringIndex(line, -1) {
				if f.contract != nil && f.contract(line, loc[0]) {
					continue
				}
				out = append(out, fmt.Sprintf("%d: 出现 %q: %s", i+1, line[loc[0]:loc[1]], f.why))
			}
		}
	}
	return out
}

// claudeCodeContract 报告 line 里 at 处的 subagent 是不是 Claude Code 的契约名: hook 事件 SubagentStart / SubagentStop (含以它开头的
// 测试名与 "SubagentStop:stop" 这样的写法), 或引号括起的 background_tasks 的 type "subagent".
func claudeCodeContract(line string, at int) bool {
	rest := line[at:]
	if strings.HasPrefix(rest, "SubagentStart") || strings.HasPrefix(rest, "SubagentStop") {
		return true
	}
	if at == 0 || !strings.HasPrefix(rest, "subagent") || len(rest) == len("subagent") {
		return false
	}
	q := line[at-1]
	return (q == '"' || q == '\'') && rest[len("subagent")] == q
}

func TestSourceUsesNoForbiddenNames(t *testing.T) {
	root := filepath.Join("..", "..")
	self := filepath.Join(root, "internal", "arch", "naming_test.go")
	scanned := 0
	for _, top := range []string{".", filepath.Join("..", "..", "web", "src")} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == "node_modules" || d.Name() == "dist" {
					return filepath.SkipDir
				}
				return nil
			}
			switch filepath.Ext(path) {
			case ".go", ".sql", ".ts", ".tsx", ".jsx":
			default:
				return nil
			}
			if path == self {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			rel, _ := filepath.Rel(root, path)
			for _, v := range violationsIn(string(b)) {
				t.Errorf("%s:%s", filepath.ToSlash(rel), v)
			}
			for _, v := range oldRoundNameViolations(string(b)) {
				t.Errorf("%s:%s", filepath.ToSlash(rel), v)
			}
			for _, v := range oldDomainNameViolations(string(b)) {
				t.Errorf("%s:%s", filepath.ToSlash(rel), v)
			}
			for _, v := range oldCopyViolations(string(b)) {
				t.Errorf("%s:%s", filepath.ToSlash(rel), v)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 200 {
		t.Fatalf("只扫到 %d 个文件: 扫描根或目录布局变了, 守卫没有生效", scanned)
	}
}

// 守卫自己要拦得住: 禁用的名字被识别 (含单引号); 规范的名字, 内置助手与模块的 Agent, 与 Claude Code 的差异说明不被误伤; 豁免只给解释差异的注释块.
func TestNamingGuardRecognisesTheForbiddenNames(t *testing.T) {
	flagged := func(src string) bool { return len(violationsIn(src)) > 0 }
	for _, bad := range []string{
		`"subagent_type":"child"`, `Kind: "Subagent"`, `subagentID := 1`, `hook.SubagentEnd`, `subagentInput(s)`, `Name: "Agent",`, `mkRole("parent", "Agent(child)")`, "tools 里写 `Agent`",
		`用 Agent(subagent_type=x) 派生`, `派生它的那次 Agent 调用`, `case "Agent":`, `Agent 工具调用 = 派生子会话`,
		`case 'Agent':`, `if (name === 'Agent') {`, "case `Agent`:",
		// 不是注释的行, 提到 Claude Code 也不放行.
		`msg := "不再沿用 Claude Code 的 subagent"`, `x := "Claude Code 的 Agent 工具"`,
		// 注释里提到 Claude Code 但不是在解释差异.
		"// 对应 Claude Code 的 subagent", "// 同 Claude Code 的 Agent 工具",
		// 块里没有那句话.
		"// 第一行\n// 第二行提到 subagent\n// 第三行",
		// subagent 不论后面跟什么都拦.
		`// 这个 subagent 模块`, `subagent 包`, `// 经 subagent 服务`,
		// 以 * 开头的代码行不是注释 (解引用), 照拦; 不在 /* */ 里的 " * " 行也一样.
		`*p = "subagent_type"`, "x := 1\n\t*p = \"subagent_type\"", "// 注释\n*name = \"subagent_type\"",
		// /* */ 块之后的代码行恢复检查, 块自己没有差异说明时块里也拦.
		"/* 说明 */\nx := \"subagent_type\"", "/*\n * 提到 subagent\n */",
	} {
		if !flagged(bad) {
			t.Errorf("旧名字没被识别: %s", bad)
		}
	}
	for _, ok := range []string{
		`hook.SubagentStart`, `Event: hook.SubagentStop`, `SubagentStart Event = "SubagentStart"`, `Kind: "subagent"`, `'type', 'subagent'`, `// SubagentStop 在父会话上触发`,
		`count(k, "SubagentStop:natural")`, `func TestSubagentStartFires(t *testing.T)`, `"role":"child"`, `Name: "SessionSpawn",`, `mkRole("parent", "SessionSpawn(child)")`, `in.AgentType`, `agent_type`,
		`setupAgent(ctx, s)`, `startAgent(`, `"User-Agent"`, `agentmod.New`, `case 'SessionSpawn':`,
		// 内置助手的名字 Agent 与指模块的 Agent.
		`AssistantName: "Agent",`, `identity("Agent")`, `strings.Contains(got, "Agent")`, `// 记下这次给 Agent 的顶层会话选的几项`, `/** 还没交给 Agent 的输入 */`,
		`Agent 模块`, `// Plugin 只经 Agent 模块的声明端口`, `// 经 Agent 模块读`, `// 用 Agent 包的函数`, `t.Fatal("配置缺失, Agent 不该装配")`,
		// 解释与 Claude Code 的差异的注释块 (块里有那句话, 每一行都放行).
		"// SessionSpawn 派生子会话 (与 Claude Code 的差异: Claude Code 用 Agent 派生,\n// 它的 subagent 不是会话).",
		"/**\n * 与 Claude Code 的差异: Claude Code 经 Agent 工具派生 subagent,\n * Ocellus 用 SessionSpawn.\n */",
		// 块里不以 * 开头的行也算注释块的一部分 (差异说明放行整块).
		"/*\n与 Claude Code 的差异: 它叫 subagent\n第二行也提 subagent\n*/",
	} {
		if flagged(ok) {
			t.Errorf("误伤了: %s -> %v", ok, violationsIn(ok))
		}
	}
	// 以 * 开头的代码行 (解引用) 紧跟在差异说明块后面, 不会被当成块里的注释行放行.
	if v := violationsIn("// 与 Claude Code 的差异: Claude Code 叫 subagent_type\n*p = \"subagent_type\""); len(v) != 1 || !strings.HasPrefix(v[0], "2:") {
		t.Errorf("星号开头的代码行要拦: %v", v)
	}
	// 差异说明块之外的行照样拦.
	if v := violationsIn("// 与 Claude Code 的差异: Claude Code 叫 subagent_type\nx := \"subagent_type\""); len(v) != 1 || !strings.HasPrefix(v[0], "2:") {
		t.Errorf("豁免只给注释块, 紧跟着的代码行照样拦: %v", v)
	}
}

// 测试文件按它守的行为 (主题) 命名, 不按产生它的轮次或审查命名: round17_test.go, review5_test.go, bugs_test.go 这类名字看不出里面守的是什么.
var scatteredTestFileName = regexp.MustCompile(`^(round|review|bugs)`)

func TestTestFilesAreNamedByTheBehaviourTheyGuard(t *testing.T) {
	root := filepath.Join("..", "..")
	scanned := 0
	for _, top := range []string{"."} {
		err := filepath.WalkDir(filepath.Join(root, top), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, "_test.go") {
				return nil
			}
			scanned++
			if scatteredTestFileName.MatchString(d.Name()) {
				t.Errorf("%s: 测试文件按行为命名 (stop_test.go, retry_test.go ...), 不叫 round*, review*, bugs*", filepath.ToSlash(path))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 100 {
		t.Fatalf("只扫到 %d 个测试文件: 扫描根或目录布局变了", scanned)
	}
	for _, bad := range []string{"round17_test.go", "round8_test.go", "review5_test.go", "bugs_test.go", "reviews_test.go"} {
		if !scatteredTestFileName.MatchString(bad) {
			t.Errorf("应当认出: %s", bad)
		}
	}
	for _, ok := range []string{"stop_test.go", "retry_test.go", "recovery_test.go", "harness_test.go", "work_test.go"} {
		if scatteredTestFileName.MatchString(ok) {
			t.Errorf("不该误伤: %s", ok)
		}
	}
}

// README 里派生子会话的工具叫 SessionSpawn, 不得写成 `Agent 工具`, `Agent 调用`, `tool_use(Agent)`; @docs 的 make check 管同样的用词.
// 解释 "与 Claude Code 的差异" 的行放过, 它旁边的行不放过.
var oldDocNames = regexp.MustCompile("Agent 工具|Agent 调用|tool_use\\(Agent\\)")

func docViolations(src string) []string {
	var out []string
	for i, line := range strings.Split(src, "\n") {
		if strings.Contains(line, differenceNote) {
			continue
		}
		if m := oldDocNames.FindString(line); m != "" {
			out = append(out, fmt.Sprintf("%d: 出现 %q: 派生子会话的工具叫 SessionSpawn", i+1, m))
		}
	}
	return out
}

func TestDocsCallTheSpawnToolSessionSpawn(t *testing.T) {
	repo := filepath.Join("..", "..", "..", "..", "..")
	for _, f := range []string{filepath.Join(repo, "README.md"), filepath.Join(repo, "README.zh-CN.md")} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, v := range docViolations(string(b)) {
			t.Errorf("%s:%s", filepath.ToSlash(f), v)
		}
		for _, v := range oldCopyViolations(string(b)) {
			t.Errorf("%s:%s", filepath.ToSlash(f), v)
		}
	}
	for _, bad := range []string{"用 Agent 工具派生", "派生它的那次 Agent 调用", "tool_use(Agent)", "# 标题\n\n- 说明 Agent 工具\n",
		// 豁免按行: 差异说明的下一行不放行.
		"与 Claude Code 的差异: Claude Code 叫 Agent 工具.\n接着一行又说 Agent 工具"} {
		if len(docViolations(bad)) == 0 {
			t.Errorf("旧名字没被识别: %q", bad)
		}
	}
	for _, ok := range []string{
		"与 Claude Code 的差异: Claude Code 的 Agent 工具, Ocellus 叫 SessionSpawn.", "与 Claude Code 的差异: Claude Code 经 Agent 调用派生.",
		"SessionSpawn 工具",
	} {
		if v := docViolations(ok); len(v) != 0 {
			t.Errorf("误伤了: %q -> %v", ok, v)
		}
	}
	// 代码里的禁用叫法被认出, 规范叫法不被误伤.
	for _, bad := range []string{"MaxConcurrentTurns: 3", "u.newTurn()", "id, err := run.Spawn(ctx, \"w\", r, \"go\")",
		"tx.BeginTurn(ctx)", "tx.EndTurn(ctx, id, end)", "s.TurnSeq", "turn_seq INT", "h.runTurn()", "h.resumeTurn()", "envInt(\"AGENT_MAX_CONCURRENT_TURNS\", 0)", "u.cancelTurn(err, 0)", "store.TurnEnd{}", "var turnSeq int"} {
		if len(oldRoundNameViolations(bad)) == 0 {
			t.Errorf("旧叫法没被识别: %s", bad)
		}
	}
	for _, ok := range []string{"MaxConcurrentRounds: 3", "u.newRound()", "run.CreateSession(ctx, \"w\", r, \"go\")", "MaxTurns: 60", "SessionSpawn(a)", "CanSpawn",
		"tx.BeginRound(ctx)", "tx.EndRound(ctx, id, end)", "round_seq", "u.interruptRound(err)", "l.emptyTurns", "maxEmptyTurnNudges", "AGENT_MAX_TURNS_MAX", "stop_reason: end_turn"} {
		if v := oldRoundNameViolations(ok); len(v) != 0 {
			t.Errorf("误伤了: %s -> %v", ok, v)
		}
	}
}

// 领域词汇的守卫要拦得住禁用的名字, 也不能误伤规范的名字.
func TestDomainNamingGuardRecognisesTheForbiddenNames(t *testing.T) {
	for _, bad := range []string{"SELECT * FROM web_properties", "model.AuditReport", "`release_project_asset`", "RunTimeout: time.Hour", "HostReport",
		"SELECT * FROM audit_reports", "INSERT INTO audit_facts (claim)", "audit_report", "audit_fact = 1", "runs_started INT", "s.runs_done"} {
		if len(oldDomainNameViolations(bad)) == 0 {
			t.Errorf("应被拦下: %q", bad)
		}
	}
	for _, ok := range []string{"SELECT * FROM sites", "`remove_asset`", "RoundTimeout: time.Hour", "HostUpsert", "workspace-write",
		"audit_reporter", "CREATE INDEX idx_inspector_runs_started_at ON inspector_runs (started_at)"} {
		if v := oldDomainNameViolations(ok); len(v) != 0 {
			t.Errorf("不该被拦: %q %v", ok, v)
		}
	}
}

// 生硬说法的守卫要拦得住禁用的说法, 也不能误伤规范的写法.
func TestCopyGuardRecognisesTheForbiddenPhrases(t *testing.T) {
	for _, bad := range []string{"一轮最多几次模型往返", "看得到它的Role: worker", "没有Role看得到", `"提供它的Role"`, "以developer role交给模型"} {
		if len(oldCopyViolations(bad)) == 0 {
			t.Errorf("应被拦下: %q", bad)
		}
	}
	for _, ok := range []string{"一轮最多几个轮次", "引用角色: worker", "没有引用角色", "作为developer消息发给模型", "role: \"developer\""} {
		if v := oldCopyViolations(ok); len(v) != 0 {
			t.Errorf("不该被拦: %q %v", ok, v)
		}
	}
}
