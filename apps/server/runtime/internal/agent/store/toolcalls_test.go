package store

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

// 调用记录的汇总: 按工具与按 Skill 分组 (Skill 按名字与作用领域, 项目一级的再按工作空间), 各结局分开数, 用时只算执行了的调用; 工作空间, Role,
// 顶层会话与时间的过滤; 每个名字最近的几次失败.
func TestToolCallAggregatesFiltersAndFailures(t *testing.T) {
	st := testStore(t)
	db := st.db
	ctx := context.Background()
	ms := func(v int64) *int64 { return &v }
	calls := []ToolCall{
		// 顶层会话 10 (工作空间 1, Role planner) 与它的子会话 11 (Role worker)
		{SessionID: 10, RootSessionID: 10, WorkspaceID: 1, Role: "planner", Tool: "Bash", Outcome: "ok", Ms: ms(100), OutputSize: 5},
		{SessionID: 10, RootSessionID: 10, WorkspaceID: 1, Role: "planner", Tool: "Bash", Outcome: "timeout", Ms: ms(900), Error: "工具 Bash 执行超时"},
		{SessionID: 11, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Bash", Outcome: "ok"}, // 没有记下用时
		{SessionID: 11, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Skill", Skill: "acme:review", SkillScope: "plugin", Outcome: "ok", Ms: ms(3)},
		{SessionID: 11, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Skill", Skill: "acme:review", SkillScope: "plugin", Outcome: "ok", Ms: ms(5)},
		{SessionID: 11, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Skill", Skill: "nope", SkillScope: "global", Outcome: "error", Ms: ms(1), Error: "没有名为 nope 的 Skill"},
		// 同名的 deploy: 工作空间 1 与 2 里各有项目一级的, 工作空间 3 里用的是全局一级的
		{SessionID: 12, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Skill", Skill: "deploy", SkillScope: "project", Outcome: "ok", Ms: ms(2)},
		{SessionID: 12, RootSessionID: 10, WorkspaceID: 1, Role: "worker", Tool: "Skill", Skill: "deploy", SkillScope: "project", Outcome: "ok", Ms: ms(2)},
		{SessionID: 21, RootSessionID: 20, WorkspaceID: 2, Role: "planner", Tool: "Skill", Skill: "deploy", SkillScope: "project", Outcome: "error", Ms: ms(1), Error: "读取 a.md: 不存在"},
		{SessionID: 30, RootSessionID: 30, WorkspaceID: 3, Role: "planner", Tool: "Skill", Skill: "deploy", SkillScope: "global", Outcome: "ok", Ms: ms(2)},
		// 顶层会话 20 (工作空间 2)
		{SessionID: 20, RootSessionID: 20, WorkspaceID: 2, Role: "planner", Tool: "Bash", Outcome: "denied", Error: "规则不许"},
		{SessionID: 20, RootSessionID: 20, WorkspaceID: 2, Role: "planner", Tool: "Ghost", Outcome: "unknown", Error: "没有这个工具: Ghost"},
	}
	if err := st.RecordToolCalls(ctx, calls); err != nil {
		t.Fatal(err)
	}
	// 一条很早以前的调用: 按时间过滤时不算
	if err := st.RecordToolCalls(ctx, []ToolCall{{SessionID: 20, RootSessionID: 20, WorkspaceID: 2, Role: "planner", Tool: "Bash", Outcome: "error"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE agent_tool_calls SET created_at = now() - interval '30 days' WHERE id = (SELECT max(id) FROM agent_tool_calls)`); err != nil {
		t.Fatal(err)
	}
	// 失败的先后: 会话 10 的超时最新
	if _, err := db.Exec(`UPDATE agent_tool_calls SET created_at = now() + interval '1 minute' WHERE outcome = 'timeout'`); err != nil {
		t.Fatal(err)
	}

	week := time.Now().Add(-7 * 24 * time.Hour)
	tools, err := st.ToolCallAggregates(ctx, ToolCallQuery{From: week})
	if err != nil {
		t.Fatal(err)
	}
	bash := byNameT(tools)["Bash"]
	if bash.Calls != 4 || bash.Sessions != 3 || bash.OK != 2 || bash.Timeouts != 1 || bash.Denied != 1 || bash.Errors != 0 {
		t.Errorf("Bash 的汇总不对: %+v", bash)
	}
	if bash.AvgMs != 500 || bash.P95Ms < 800 { // 只算 100 与 900 两次
		t.Errorf("用时只算执行了的调用: avg=%d p95=%d", bash.AvgMs, bash.P95Ms)
	}
	if g := byNameT(tools)["Ghost"]; g.Unknown != 1 {
		t.Errorf("不存在的工具要单独数: %+v", g)
	}

	// 全部时间: 早先那次也算
	all, _ := st.ToolCallAggregates(ctx, ToolCallQuery{})
	if byNameT(all)["Bash"].Calls != 5 {
		t.Errorf("不限时间时 Bash 应有 5 次: %+v", byNameT(all)["Bash"])
	}

	for name, c := range map[string]struct {
		q    ToolCallQuery
		bash int
	}{
		"工作空间":     {ToolCallQuery{From: week, WorkspaceID: 1}, 3},
		"Role":     {ToolCallQuery{From: week, Role: "worker"}, 1},
		"顶层会话含子会话": {ToolCallQuery{From: week, RootSessionIDs: []int64{10}}, 3},
		"没有顶层会话":   {ToolCallQuery{From: week, RootSessionIDs: []int64{}}, 0},
		"会话":       {ToolCallQuery{From: week, SessionID: 20}, 1},
	} {
		got, err := st.ToolCallAggregates(ctx, c.q)
		if err != nil {
			t.Fatal(err)
		}
		if n := byNameT(got)["Bash"].Calls; n != c.bash {
			t.Errorf("%s: Bash %d 次, want %d", name, n, c.bash)
		}
	}

	skills, err := st.SkillCallAggregates(ctx, ToolCallQuery{From: week})
	if err != nil {
		t.Fatal(err)
	}
	bySkill := map[string]CallAggregate{}
	for _, a := range skills {
		bySkill[fmt.Sprintf("%s/%s/%d", a.Name, a.Scope, a.WorkspaceID)] = a
	}
	if len(bySkill) != 5 {
		t.Errorf("Skill 按名字与作用领域分组, 项目一级的再按工作空间分开: %v", bySkill)
	}
	if r := bySkill["acme:review/plugin/0"]; r.Calls != 2 || r.OK != 2 {
		t.Errorf("Skill 按名字分组, 读参考文件单独数: %+v", r)
	}
	if n := bySkill["nope/global/0"]; n.Errors != 1 {
		t.Errorf("加载失败的 Skill 名也要列出: %+v", n)
	}
	if d := bySkill["deploy/project/1"]; d.Calls != 2 || d.Sessions != 1 {
		t.Errorf("工作空间 1 里项目一级的 deploy: %+v", d)
	}
	if d := bySkill["deploy/project/2"]; d.Calls != 1 || d.Errors != 1 {
		t.Errorf("工作空间 2 里项目一级的 deploy 单独数: %+v", d)
	}
	if d := bySkill["deploy/global/0"]; d.Calls != 1 || d.OK != 1 {
		t.Errorf("全局一级的 deploy 不分工作空间: %+v", d)
	}
	skillFails, err := st.RecentSkillFailures(ctx, ToolCallQuery{From: week}, 5)
	if err != nil {
		t.Fatal(err)
	}
	var failed []string
	for _, f := range skillFails {
		failed = append(failed, fmt.Sprintf("%s/%s/%d", f.Name, f.Scope, f.WorkspaceID))
	}
	if strings.Join(failed, " ") != "deploy/project/2 nope/global/1" {
		t.Errorf("Skill 的失败带上名字, 作用领域与工作空间: %v", failed)
	}

	fails, err := st.RecentToolFailures(ctx, ToolCallQuery{From: week}, 1)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range fails {
		got[f.Name] = f.Outcome
	}
	if len(fails) != 3 || got["Bash"] != "timeout" || got["Ghost"] != "unknown" || got["Skill"] != "error" {
		t.Errorf("每个工具只取最近的 1 次失败: %+v", fails)
	}
}

// 各 Role 跑过的会话从用量记录与调用记录里数 (供应商不报用量的会话靠调用记录), 按工作空间分开: 按顶层会话过滤时子会话也算.
func TestSessionsByRoleCountsFromBothLedgers(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	for _, u := range []Usage{
		{SessionID: 10, RootSessionID: 10, WorkspaceID: 1, Role: "planner"},
		{SessionID: 10, RootSessionID: 10, WorkspaceID: 1, Role: "planner"},
		{SessionID: 11, RootSessionID: 10, WorkspaceID: 1, Role: "worker"},
		{SessionID: 20, RootSessionID: 20, WorkspaceID: 2, Role: "planner"},
	} {
		if err := st.RecordUsage(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.RecordToolCalls(ctx, []ToolCall{
		{SessionID: 10, RootSessionID: 10, WorkspaceID: 1, Role: "planner", Tool: "Read", Outcome: "ok"},
		{SessionID: 30, RootSessionID: 30, WorkspaceID: 1, Role: "planner", Tool: "Read", Outcome: "ok"}, // 没有用量的会话
	}); err != nil {
		t.Fatal(err)
	}
	got, err := st.SessionsByRole(ctx, ToolCallQuery{})
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]map[int64]int{"planner": {1: 2, 2: 1}, "worker": {1: 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("全部, 按工作空间分开: %v", got)
	}
	got, _ = st.SessionsByRole(ctx, ToolCallQuery{RootSessionIDs: []int64{10}})
	if want := map[string]map[int64]int{"planner": {1: 1}, "worker": {1: 1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("顶层会话 10: %v", got)
	}
}

func byNameT(aggs []CallAggregate) map[string]CallAggregate {
	out := map[string]CallAggregate{}
	for _, a := range aggs {
		out[a.Name] = a
	}
	return out
}
