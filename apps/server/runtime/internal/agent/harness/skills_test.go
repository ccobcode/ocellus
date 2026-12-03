package harness

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/hook"
	"github.com/ccobcode/ocellus/runtime/internal/agent/loop"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/session"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
)

type skillCatalog struct {
	testCatalog
	skills []skill.Skill
	// project 是各工作空间里项目一级的 Skill, 同名时盖过 skills 里的 (同 plugin.Catalog).
	project map[int64][]skill.Skill
}

func (c skillCatalog) Skills() []skill.Skill                         { return c.skills }
func (c skillCatalog) ProjectSkills(workspaceID int64) []skill.Skill { return c.project[workspaceID] }
func (c skillCatalog) SkillsFor(r *role.Role, workspaceID int64) []skill.Skill {
	out := slices.Clone(c.project[workspaceID])
	for _, s := range c.skills {
		local := slices.ContainsFunc(out, func(p skill.Skill) bool { return p.Name == s.Name })
		if !local && (s.Scope == skill.ScopeGlobal || slices.Contains(r.Skills, s.Name)) {
			out = append(out, s)
		}
	}
	return out
}

func testSkills(t *testing.T, global bool, bodies map[string]string) []skill.Skill {
	t.Helper()
	fsys := fstest.MapFS{}
	for name, body := range bodies {
		fsys["skills/"+name+"/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: 描述 " + name + "\n---\n" + body)}
	}
	fsys["skills/guide/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: guide\ndescription: 带参考文件\n---\n正文")}
	fsys["skills/guide/references/more.md"] = &fstest.MapFile{Data: []byte("参考内容")}
	scope := skill.ScopePlugin
	if global {
		scope = skill.ScopeGlobal
	}
	out, err := skill.Load(fsys, "p:", scope)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func newSkillEnv(t *testing.T, db *sql.DB, m ModelPort, skills []skill.Skill, roles ...*role.Role) *env {
	t.Helper()
	return newSkillEnvCfg(t, db, m, Config{}, skills, roles...)
}

func newSkillEnvCfg(t *testing.T, db *sql.DB, m ModelPort, cfg Config, skills []skill.Skill, roles ...*role.Role) *env {
	t.Helper()
	return newProjectSkillEnv(t, db, m, cfg, skills, nil, roles...)
}

// newProjectSkillEnv 同 newSkillEnvCfg, 另给各工作空间里项目一级的 Skill.
func newProjectSkillEnv(t *testing.T, db *sql.DB, m ModelPort, cfg Config, skills []skill.Skill, project map[int64][]skill.Skill, roles ...*role.Role) *env {
	t.Helper()
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	cat := skillCatalog{testCatalog: testCatalog{}, skills: skills, project: project}
	for _, r := range roles {
		cat.testCatalog[r.Name] = r
	}
	h, err := newSubscribed(Deps{Store: st, Tools: builtinRegistry(), Catalog: cat, Model: m, Workspaces: testWorkspaces{}, Config: cfg})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return &env{h: h, st: st}
}

// runRound 用输入 "go" 建一个 Role 的会话, 等它跑完第一轮.
func runRound(t *testing.T, e *env, role string) *session.Session {
	t.Helper()
	s, err := e.h.CreateSession(context.Background(), CreateParams{WorkspaceID: 1, Role: role, Input: "go"})
	if err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 1)
	return s
}

func lastToolOutput(req loop.Request) string {
	for _, p := range req.Messages[len(req.Messages)-1].Parts {
		if p.Type == "tool_result" {
			return p.Output
		}
	}
	return ""
}

// lastAttached 是请求最后一条消息里附在工具结果后面的文字 (按调用的 id).
func lastAttached(req loop.Request) map[string]string {
	out := map[string]string{}
	for _, p := range req.Messages[len(req.Messages)-1].Parts {
		if p.Type == "text" && p.ToolUseID != "" {
			out[p.ToolUseID] = p.Text
		}
	}
	return out
}

// 系统提示只放清单, 全文要经 Skill 工具取; 看不到的 Skill 不在清单里, 也取不到.
func TestSkillListAndToolFollowWhatTheRoleSees(t *testing.T) {
	db := openDB(t)
	var system, listing string
	var tools []string
	var outputs []string
	var attached []map[string]string
	var n atomic.Int32
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		if i := n.Add(1); i > 1 {
			outputs = append(outputs, lastToolOutput(req))
			attached = append(attached, lastAttached(req))
		}
		switch n.Load() {
		case 1:
			system = strings.Join(req.System, "\n")
			listing = req.Messages[0].Parts[0].Text
			for _, d := range req.Tools {
				tools = append(tools, d.Name)
			}
			return call("c1", "Skill", `{"skill":"p:listed"}`), nil
		case 2:
			return call("c2", "Skill", `{"skill":"p:hidden"}`), nil
		case 3:
			return call("c3", "Skill", `{"skill":"p:listed"}`), nil
		default:
			return text("done"), nil
		}
	}}
	skills := testSkills(t, false, map[string]string{"listed": "全文 listed", "hidden": "全文 hidden"})
	chat := &role.Role{Name: "chat", Skills: []string{"p:listed", "p:guide"}}
	e := newSkillEnv(t, db, m, skills, chat)
	s := runRound(t, e, "chat")

	// Skill 清单是上下文开头的 skill-listing 领域 (不在系统提示里), 只列这个 Role 看得到的, 不带全文.
	if !strings.Contains(listing, "- p:listed: 描述 listed") || strings.Contains(listing, "p:hidden") || strings.Contains(listing, "全文 listed") || strings.Contains(system, "p:listed") {
		t.Errorf("系统提示 = %q, Skill 清单 = %q", system, listing)
	}
	if !slices.Contains(tools, "Skill") {
		t.Errorf("看得到 Skill 的 Role 要自动带上工具: %v", tools)
	}
	// 全文不是工具结果, 附在结果后面; 报错是普通的工具结果, 不附内容; 账本上已经有同一份全文时只回一句已加载.
	if len(outputs) != 3 || strings.Contains(outputs[0], "全文 listed") || !strings.Contains(outputs[1], "Unknown skill") || outputs[2] != "p:listed is already loaded above; instructions unchanged." {
		t.Errorf("工具结果 = %q", outputs)
	}
	if len(attached) != 3 || attached[0]["c1"] != "全文 listed" || len(attached[1]) != 0 || len(attached[2]) != 0 {
		t.Errorf("附着的内容 = %q", attached)
	}
	// 取错名字时报错要列出可用 Skill (只列这个 Role 看得到的), 模型能照着改.
	if _, list, ok := strings.Cut(outputs[1], "Available skills: "); !ok || !strings.Contains(list, "p:listed") || !strings.Contains(list, "p:guide") || strings.Contains(list, "p:hidden") {
		t.Errorf("报错应列出可用 Skill: %q", outputs[1])
	}

	// 压缩后只放回附上了全文的: 名字不对的与没加载过的不算.
	if got := e.h.loadedSkillsText(s.ID, 200_000); !strings.Contains(got, "全文 listed") || strings.Contains(got, "p:hidden") || strings.Contains(got, "p:guide") {
		t.Errorf("放回的内容 = %q", got)
	}
}

// 项目一级的 Skill 按会话的工作空间取: 只进那个工作空间里会话的清单, Skill 工具与 /名字 也只认那里的, 同名时盖过全局一级的.
// 交给模型的全文前写明它在工作空间目录里的目录 (绝对路径), 参考文件用 Read 读; 全局一级的写它在运行时目录里的目录. 参数同 /名字 一样代入.
func TestProjectSkillsFollowTheSessionsWorkspace(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	systems, outputs, attached, inputs := map[string]string{}, map[string][]string{}, map[string][]string{}, map[string][]string{}
	m := &scriptModel{handler: func(_ string, req loop.Request, step int) (loop.Reply, error) {
		mu.Lock()
		defer mu.Unlock()
		texts := userTexts(req)
		first := inputText(req)
		if step == 0 {
			systems[first], inputs[first] = contextTexts(req), texts
		} else {
			outputs[first] = append(outputs[first], lastToolOutput(req))
			for _, v := range lastAttached(req) {
				attached[first] = append(attached[first], v)
			}
		}
		switch {
		case strings.HasPrefix(first, "<command-name>/"):
			return text("done"), nil
		case step == 0:
			return call("c1", "Skill", `{"skill":"deploy"}`), nil
		case step == 1 && first == "in 1":
			return call("c2", "Skill", `{"skill":"deploy","args":"staging"}`), nil
		default:
			return text("done"), nil
		}
	}}
	global, errs := skill.Scan(skill.At(fstest.MapFS{"skills/deploy/SKILL.md": &fstest.MapFile{Data: []byte("---\nname: deploy\ndescription: 全局的部署\n---\n全局正文")}}, "/srv/ocellus"), "", skill.ScopeGlobal)
	project, errs2 := skill.Scan(skill.At(fstest.MapFS{
		"skills/deploy/SKILL.md":       &fstest.MapFile{Data: []byte("---\nname: deploy\ndescription: 项目的部署\n---\n项目正文 $ARGUMENTS")},
		"skills/deploy/scripts/run.sh": &fstest.MapFile{Data: []byte("echo hi\n")},
		"skills/runbook/SKILL.md":      &fstest.MapFile{Data: []byte("---\nname: runbook\ndescription: 只有项目里有\n---\n值班")},
	}, "/srv/ocellus/workspaces/1"), "", skill.ScopeProject)
	if len(errs)+len(errs2) > 0 {
		t.Fatal(errs, errs2)
	}
	projects := map[int64][]skill.Skill{1: project}
	e := newProjectSkillEnv(t, db, m, Config{}, global, projects, mkRole("chat"))
	ctx := context.Background()
	ids := map[string]int64{}
	for _, in := range []struct {
		ws   int64
		text string
	}{{1, "in 1"}, {2, "in 2"}, {1, "/deploy prod"}} {
		s, err := e.h.CreateSession(ctx, CreateParams{WorkspaceID: in.ws, Role: "chat", Input: in.text})
		if err != nil {
			t.Fatal(err)
		}
		e.waitRoundsDone(t, s.ID, 1)
		ids[in.text] = s.ID
	}

	// 调用记录写着加载的是哪一级: 工作空间 1 里是项目一级的, 工作空间 2 里是全局一级的
	rows, err := db.Query(`SELECT skill || '/' || skill_scope || '/' || workspace_id FROM agent_tool_calls WHERE tool = 'Skill' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	var recorded []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		recorded = append(recorded, r)
	}
	if got := strings.Join(recorded, " "); got != "deploy/project/1 deploy/project/1 deploy/global/2" {
		t.Errorf("调用记录里的作用领域: %s", got)
	}

	// 调用统计按作用领域分开数, 项目一级的再按工作空间: 限定了工作空间 (或会话, 取它的工作空间) 时对照那里的项目一级 Skill, 被它盖过的全局一级的
	// 在那里看不到; 不限定时对照范围里涉及的每个工作空间, 全局一级的只数没被盖过的工作空间里的会话.
	type row struct {
		registered     bool
		calls, offered int
		roles          string
	}
	for _, c := range []struct {
		q    ToolCallQuery
		want map[string]row
	}{
		// 会话从用量与调用记录里数: 只用了 /deploy 的会话没有用量 (假模型不报) 也没有调用, 不算
		{ToolCallQuery{From: time.Unix(0, 0), WorkspaceID: 1}, map[string]row{
			"deploy/project/1":  {true, 2, 1, "chat"},
			"runbook/project/1": {true, 0, 1, "chat"},
		}},
		{ToolCallQuery{From: time.Unix(0, 0), SessionID: ids["in 1"]}, map[string]row{
			"deploy/project/1":  {true, 2, 1, "chat"},
			"runbook/project/1": {true, 0, 1, "chat"},
		}},
		{ToolCallQuery{From: time.Unix(0, 0), WorkspaceID: 2}, map[string]row{
			"deploy/global/0": {true, 1, 1, "chat"},
		}},
		{ToolCallQuery{From: time.Unix(0, 0)}, map[string]row{
			"deploy/project/1":  {true, 2, 1, "chat"},
			"runbook/project/1": {true, 0, 1, "chat"},
			"deploy/global/0":   {true, 1, 1, "chat"},
		}},
	} {
		report, err := e.h.ToolCallReport(ctx, c.q)
		if err != nil {
			t.Fatal(err)
		}
		got := map[string]row{}
		for _, u := range report.Skills {
			got[fmt.Sprintf("%s/%s/%d", u.Name, u.Scope, u.WorkspaceID)] = row{u.Registered, u.Calls, u.Offered, strings.Join(u.Roles, ",")}
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v:\n%v\nwant %v", c.q, got, c.want)
		}
	}
	report, err := e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range report.Skills {
		raw, _ := json.Marshal(u)
		if (u.Scope == skill.ScopeProject) != strings.Contains(string(raw), `"workspace_id":1`) || !strings.Contains(string(raw), `"scope":"`+u.Scope+`"`) {
			t.Errorf("每行带 scope, 项目一级的带 workspace_id: %s", raw)
		}
	}
	// 工作空间 1 删了项目一级的 deploy: 它的调用仍记在那一行, 算不存在; 全局一级的 deploy 在工作空间 1 里不再被盖过
	projects[1] = slices.DeleteFunc(slices.Clone(project), func(s skill.Skill) bool { return s.Name == "deploy" })
	report, err = e.h.ToolCallReport(ctx, ToolCallQuery{From: time.Unix(0, 0)})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range report.Skills {
		switch fmt.Sprintf("%s/%s/%d", u.Name, u.Scope, u.WorkspaceID) {
		case "deploy/project/1":
			if u.Registered || u.Calls != 2 || len(u.Roles) != 0 || u.Offered != 0 {
				t.Errorf("删了的项目一级 Skill: %+v", u)
			}
		case "deploy/global/0":
			if !u.Registered || u.Calls != 1 || u.Offered != 2 {
				t.Errorf("没被盖过的工作空间里的会话都算: %+v", u)
			}
		}
	}
	mu.Lock()
	defer mu.Unlock()

	dirLine := "Base directory for this skill: " + filepath.Join("/srv/ocellus/workspaces/1", "skills", "deploy")
	if !strings.Contains(systems["in 1"], "- deploy: 项目的部署") || !strings.Contains(systems["in 1"], "- runbook: 只有项目里有") || strings.Contains(systems["in 1"], "全局的部署") {
		t.Errorf("工作空间 1 的清单用项目一级的: %q", systems["in 1"])
	}
	if want := []string{dirLine + "\n\n项目正文 ", dirLine + "\n\n项目正文 staging"}; !slices.Equal(attached["in 1"], want) {
		t.Errorf("加载项目一级的 Skill 写明目录, args 代入全文: %q", attached["in 1"])
	}
	if !strings.Contains(systems["in 2"], "- deploy: 全局的部署") || strings.Contains(systems["in 2"], "项目") {
		t.Errorf("工作空间 2 只有全局一级的: %q", systems["in 2"])
	}
	if want := "Base directory for this skill: " + filepath.Join("/srv/ocellus", "skills", "deploy") + "\n\n全局正文"; len(attached["in 2"]) != 1 || attached["in 2"][0] != want {
		t.Errorf("全局一级的 Skill 写明它在运行时目录里的绝对路径: %q", attached["in 2"])
	}
	if got := inputs[commandTags("deploy", "prod")]; len(got) != 2 || got[0] != dirLine+"\n\n项目正文 prod" {
		t.Errorf("/名字 调用项目一级的 Skill, 附上的全文同样写明目录: %q", got)
	}
}

// 全文附在这一批全部工具结果的后面, 不受工具输出上限约束; 被 PreToolUse 拒绝的加载没有附上全文, 压缩后也不放回.
func TestSkillBodyIsAttachedAfterTheBatchResults(t *testing.T) {
	db := openDB(t)
	var last loop.Message
	var n atomic.Int32
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		switch n.Add(1) {
		case 1:
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "c1", Name: "Skill", Input: json.RawMessage(`{"skill":"p:long"}`)},
				{Type: "tool_call", ToolUseID: "c2", Name: "StepList", Input: json.RawMessage(`{}`)},
			}}, nil
		case 2:
			last = req.Messages[len(req.Messages)-1]
			return call("c3", "Skill", `{"skill":"p:denied"}`), nil
		default:
			return text("done"), nil
		}
	}}
	long := strings.Repeat("中", 100)
	skills := testSkills(t, true, map[string]string{"long": long, "denied": "全文 denied"})
	e := newSkillEnvCfg(t, db, m, Config{MaxToolOutput: 50}, skills, &role.Role{Name: "chat", Tools: []string{"StepList"}})
	e.h.RegisterHook(hook.Hook{Name: "deny", Event: hook.PreToolUse, Matcher: "Skill", Handle: func(_ context.Context, in hook.Input) (hook.Output, error) {
		if strings.Contains(string(in.ToolInput), "p:denied") {
			return denyOut("no"), nil
		}
		return hook.Output{}, nil
	}})
	s := runRound(t, e, "chat")

	var kinds []string
	for _, p := range last.Parts {
		kinds = append(kinds, p.Type+":"+p.ToolUseID)
	}
	if got := strings.Join(kinds, ","); got != "tool_result:c1,tool_result:c2,text:c1" {
		t.Fatalf("全文要排在这批的全部结果之后: %s", got)
	}
	if body := last.Parts[2].Text; body != long {
		t.Errorf("全文不受工具输出上限约束: %q", body)
	}
	if got := e.h.loadedSkillsText(s.ID, 200_000); !strings.Contains(got, long) || strings.Contains(got, "p:denied") {
		t.Errorf("放回的内容 = %q", got)
	}
}

// 同 Claude Code: 上下文里已经有一样的全文时, 再加载只回一句; 压缩后放回的完整一份也算, 放回时截断了的不算, 照常附上全文.
func TestReloadingASkillAlreadyInContextOnlyNotes(t *testing.T) {
	db := openDB(t)
	type seen struct {
		output   string
		attached bool
	}
	var got []seen
	var turn atomic.Int32
	m := &roleCtxModel{fn: func(_ context.Context, _ string, req loop.Request, _ int) (loop.Reply, error) {
		if isSummaryRequest(req) {
			return text("<summary>摘要</summary>"), nil
		}
		i := turn.Add(1)
		if i > 1 {
			got = append(got, seen{lastToolOutput(req), len(lastAttached(req)) > 0})
		}
		switch i {
		case 1, 2, 5:
			return call(fmt.Sprintf("c%d", i), "Skill", `{"skill":"p:a"}`), nil
		case 3, 6:
			return call(fmt.Sprintf("c%d", i), "Skill", `{"skill":"p:big"}`), nil
		case 4:
			rep := call("c4", "StepList", `{}`)
			rep.Usage = loop.Usage{Input: 190_000} // 下一次调用之前压缩
			return rep, nil
		default:
			return text("done"), nil
		}
	}}
	skills := testSkills(t, true, map[string]string{"a": "全文 a", "big": strings.Repeat("中", 6000)}) // big 放回时超过单个上限
	e := newSkillEnv(t, db, m, skills, &role.Role{Name: "chat", Tools: []string{"StepList"}})
	s := runRound(t, e, "chat")
	if msgs, _, _ := compactionCount(t, db, s.ID); msgs != 1 {
		t.Fatalf("要压缩一次, 实际 %d 次", msgs)
	}
	if len(got) != 6 {
		t.Fatalf("模型调用 %d 次", len(got)+1)
	}
	for i, want := range []bool{true, false, true, false, false, true} {
		if got[i].attached != want {
			t.Errorf("第 %d 次调用的结果: 附上全文 = %v, 应为 %v (%q)", i+1, got[i].attached, want, got[i].output)
		}
	}
	if !strings.Contains(got[1].output, "is already loaded above") || !strings.Contains(got[4].output, "is already loaded above") {
		t.Errorf("重复加载只回一句已加载: %q, %q", got[1].output, got[4].output)
	}
}

// 压缩后放回的是加载时附上的那份, 不是磁盘上的当前版本.
func TestReattachedSkillIsTheContentAsLoaded(t *testing.T) {
	db := openDB(t)
	var n atomic.Int32
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		if n.Add(1) == 1 {
			return call("c1", "Skill", `{"skill":"p:a"}`), nil
		}
		return text("done"), nil
	}}
	r := &role.Role{Name: "chat"}
	e := newSkillEnv(t, db, m, testSkills(t, true, map[string]string{"a": "旧版本"}), r)
	s := runRound(t, e, "chat")

	changed := newSkillEnv(t, db, m, testSkills(t, true, map[string]string{"a": "新版本"}), r)
	if got := changed.h.loadedSkillsText(s.ID, 200_000); !strings.Contains(got, "旧版本") || strings.Contains(got, "新版本") {
		t.Errorf("放回的内容 = %q", got)
	}
}

// 和挂起的调用同一批加载的 Skill: 全文随批次落库, 续跑写结果时照样附上.
func TestSkillLoadedInASuspendedBatchKeepsItsBody(t *testing.T) {
	db := openDB(t)
	var last loop.Message
	m := &roleCtxModel{fn: func(_ context.Context, r string, req loop.Request, step int) (loop.Reply, error) {
		if r == "child" {
			return text("child done"), nil
		}
		switch step {
		case 0:
			return loop.Reply{Stop: "tool_use", Parts: []loop.Part{
				{Type: "tool_call", ToolUseID: "c1", Name: "Skill", Input: json.RawMessage(`{"skill":"p:a"}`)},
				{Type: "tool_call", ToolUseID: "c2", Name: "SessionSpawn", Input: json.RawMessage(`{"description":"d","prompt":"p","role":"child","run_in_background":false}`)},
			}}, nil
		case 1:
			last = req.Messages[len(req.Messages)-1]
		}
		return text("done"), nil
	}}
	parent := &role.Role{Name: "parent", Tools: []string{"SessionSpawn(child)"}, MaxTurns: 20}
	e := newSkillEnv(t, db, m, testSkills(t, true, map[string]string{"a": "全文 a"}), parent, mkRole("child"))
	runRound(t, e, "parent")
	var body string
	for _, p := range last.Parts {
		if p.Type == "text" && p.ToolUseID == "c1" {
			body = p.Text
		}
	}
	if !strings.Contains(body, "全文 a") {
		t.Fatalf("续跑写的结果里没有附上全文: %+v", last.Parts)
	}
}

func TestRoleWithoutSkillsHasNeitherListNorTool(t *testing.T) {
	db := openDB(t)
	var listed bool
	var tools []string
	m := &scriptModel{handler: func(_ string, req loop.Request, _ int) (loop.Reply, error) {
		listed = strings.Contains(contextTexts(req), "available for use with the Skill tool")
		for _, d := range req.Tools {
			tools = append(tools, d.Name)
		}
		return text("done"), nil
	}}
	e := newSkillEnv(t, db, m, testSkills(t, false, nil), &role.Role{Name: "chat"})
	runRound(t, e, "chat")
	if listed || slices.Contains(tools, "Skill") {
		t.Errorf("Skill 清单 %v, 工具 %v", listed, tools)
	}
}

// 连续压缩两次, 每次之后加载过的 Skill 都回到上下文: 第二次只能从压缩之前的历史里读到调用.
func TestLoadedSkillComesBackAfterEveryCompaction(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var seen []string
	var turn atomic.Int32
	m := &roleCtxModel{fn: func(_ context.Context, _ string, req loop.Request, _ int) (loop.Reply, error) {
		if isSummaryRequest(req) {
			return text("<summary>摘要</summary>"), nil
		}
		var all strings.Builder
		for _, msg := range req.Messages {
			for _, p := range msg.Parts {
				all.WriteString(p.Text)
			}
		}
		mu.Lock()
		seen = append(seen, all.String())
		mu.Unlock()
		var rep loop.Reply
		switch turn.Add(1) {
		case 1:
			rep = call("c1", "Skill", `{"skill":"p:method"}`)
		case 2, 3:
			rep = call("c2", "StepList", `{}`)
		default:
			return text("done"), nil
		}
		rep.Usage = loop.Usage{Input: 190_000}
		return rep, nil
	}}
	skills := testSkills(t, true, map[string]string{"method": "第一步先探测"})
	e := newSkillEnv(t, db, m, skills, &role.Role{Name: "chat", Tools: []string{"StepList"}})
	s := runRound(t, e, "chat")
	if msgs, _, _ := compactionCount(t, db, s.ID); msgs < 2 {
		t.Fatalf("要压缩至少两次, 实际 %d 次", msgs)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) < 3 {
		t.Fatalf("模型调用 %d 次", len(seen))
	}
	for i, text := range seen[1:] {
		if !strings.Contains(text, "### Skill: p:method\n") || !strings.Contains(text, "第一步先探测") {
			t.Errorf("第 %d 次压缩之后 Skill 没有放回: %q", i+1, text)
		}
	}
}

func TestReattachedSkillsStayWithinBudget(t *testing.T) {
	db := openDB(t)
	order := []string{"p:small", "p:big", "p:huge"}
	var n atomic.Int32
	m := &scriptModel{handler: func(string, loop.Request, int) (loop.Reply, error) {
		i := int(n.Add(1)) - 1
		if i < len(order) {
			return call("c"+order[i], "Skill", `{"skill":"`+order[i]+`"}`), nil
		}
		if i == len(order) {
			return call("cx", "Skill", `{"skill":"p:none"}`), nil
		}
		return text("done"), nil
	}}
	skills := testSkills(t, true, map[string]string{
		"small": "短",
		"big":   strings.Repeat("中", 6000),   // 18000 字节, 超过单个上限
		"huge":  strings.Repeat("x", 15_000), // 刚好是单个上限
	})
	r := &role.Role{Name: "chat"}
	e := newSkillEnv(t, db, m, skills, r)
	s := runRound(t, e, "chat")

	all := e.h.loadedSkillsText(s.ID, 200_000)
	huge, big, small := strings.Index(all, "### Skill: p:huge\n"), strings.Index(all, "### Skill: p:big\n"), strings.Index(all, "### Skill: p:small\n")
	if huge < 0 || big < huge || small < big {
		t.Fatalf("最近加载的要在前面: %d %d %d", huge, big, small)
	}
	if strings.Contains(all, "p:none") {
		t.Error("不存在的 Skill 不该放回")
	}
	if !strings.Contains(all, "(Truncated here;") || strings.Contains(all, strings.Repeat("中", 5001)) {
		t.Error("超过单个上限要截断并注明")
	}
	if strings.ContainsRune(all, '\uFFFD') {
		t.Error("截断不能切开一个字符")
	}

	// 窗口的四分之一只够放下最近的一个: 总量受窗口限制, 放不下的列出名字.
	tight := e.h.loadedSkillsText(s.ID, 20_000)
	if !strings.Contains(tight, "### Skill: p:huge\n") || strings.Contains(tight, "### Skill: p:big\n") {
		t.Fatalf("窗口小时放回太多: %.80q", tight)
	}
	if !strings.Contains(tight, "did not fit") || !strings.Contains(tight, "p:big, p:small") {
		t.Errorf("放不下的 Skill 要列出名字: %q", tight[len(tight)-120:])
	}
}

// 用户用 /名字 调用 Skill, 同 Claude Code: 输入换成命令标签, 后面紧跟全文 (参数代入 $ARGUMENTS); 不是 Skill 的 /xxx 原样交给模型; 压缩后放回.
func TestSlashSkillAttachesTheBodyWithArguments(t *testing.T) {
	db := openDB(t)
	var mu sync.Mutex
	var reqs []loop.Request
	m := &roleCtxModel{fn: func(_ context.Context, _ string, req loop.Request, _ int) (loop.Reply, error) {
		if isSummaryRequest(req) {
			return text("<summary>摘要</summary>"), nil
		}
		mu.Lock()
		reqs = append(reqs, req)
		mu.Unlock()
		return text("done"), nil
	}}
	skills := testSkills(t, true, map[string]string{"review": "核对 $ARGUMENTS[0] 的第 $1 节"})
	e := newSkillEnv(t, db, m, skills, &role.Role{Name: "chat", Tools: []string{"StepList"}})
	ctx := context.Background()
	s, _ := e.h.CreateSession(ctx, CreateParams{WorkspaceID: 1, Role: "chat", Input: "/p:review api.md 3"})
	e.waitRoundsDone(t, s.ID, 1)
	if err := e.h.Send(ctx, s.ID, SendParams{Text: "/nothing here"}); err != nil {
		t.Fatal(err)
	}
	e.waitRoundsDone(t, s.ID, 2)
	mu.Lock()
	first := userTexts(reqs[0])
	second := userTexts(reqs[1])
	mu.Unlock()
	if len(first) != 2 || first[0] != "核对 api.md 的第 3 节" || first[1] != commandTags("p:review", "api.md 3") {
		t.Fatalf("全文, 命令标签: %q", first)
	}
	if last := second[len(second)-1]; last != "/nothing here" {
		t.Fatalf("不是 Skill 的原样交给模型: %q", last)
	}
	if got := e.h.loadedSkillsText(s.ID, 200_000); !strings.Contains(got, "核对 api.md 的第 3 节") {
		t.Fatalf("压缩后放回调用时附上的全文: %q", got)
	}
}
