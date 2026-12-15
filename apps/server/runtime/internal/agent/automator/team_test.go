package automator_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// teamRoster 是测试用的两份模板: a 一个职能一位, b 的 executor 有两位, 另有一位不担任职能的辅助 Role.
func teamRoster(plugin string) automator.TeamTemplates {
	r := func(name, function string) automator.TeamRole {
		return automator.TeamRole{Name: plugin + ":" + name, Function: function, Lifecycle: "oneshot"}
	}
	return automator.TeamTemplates{
		Functions: []automator.TeamFunction{{ID: "planner", Label: "planner", Hint: "派发"}, {ID: "executor", Label: "executor", Hint: "执行"}},
		Templates: []automator.TeamTemplate{
			{ID: "a", Label: "A", Roles: []automator.TeamRole{r("a-planner", "planner"), r("a-exec", "executor")}, Skills: []string{"recon"}},
			{ID: "b", Label: "B", Roles: []automator.TeamRole{r("b-planner", "planner"), r("b-exec1", "executor"), r("b-exec2", "executor"), r("b-aux", "")}},
		},
	}
}

// fakeTeam 是测试用的团队模板端口: 提供可选模板清单与按模板返回 Skill 目录.
type fakeTeam struct {
	mu     sync.Mutex
	roster automator.TeamTemplates
	skills map[string]automator.TeamSkills
	calls  []string
	err    error
}

func (f *fakeTeam) port() *automator.TeamPort {
	call := func(format string, args ...any) error {
		f.calls = append(f.calls, fmt.Sprintf(format, args...))
		return f.err
	}
	p := &automator.TeamPort{
		Templates: func(context.Context) (*automator.TeamTemplates, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if err := call("templates"); err != nil {
				return nil, err
			}
			out := f.roster
			return &out, nil
		},
		Edit: func(_ context.Context, op string, params map[string]any) (json.RawMessage, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if err := call("%s %v", op, params["template"]); err != nil {
				return nil, err
			}
			return json.RawMessage(`{}`), nil
		},
	}
	if f.skills != nil {
		p.Skills = func(_ context.Context, template string) (*automator.TeamSkills, error) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if err := call("skills %s", template); err != nil {
				return nil, err
			}
			s := f.skills[template]
			return &s, nil
		}
	}
	return p
}

// 模板与 Skill 经声明了团队模板的 Automator 的端口读取: 没声明的报 ErrNoTeam, 没有这个 Automator 报 ErrNotFound;
// 插件报错或给的 skills 目录不是绝对路径算 ErrTeamCall. 列表里的 Automator 带 team.
func TestTeamCallsGoThroughTheAutomatorsPort(t *testing.T) {
	ctx := context.Background()
	dir := filepath.Join(t.TempDir(), "skills")
	team := &fakeTeam{
		roster: teamRoster("t"),
		skills: map[string]automator.TeamSkills{
			"b":   {Template: "b", Dir: dir},
			"rel": {Template: "rel", Dir: "templates/b/skills"},
		},
	}
	bare := &fakeTeam{roster: teamRoster("t")}
	eng, err := automator.NewEngine(nil, nil,
		automator.Automator{ID: "t:flow", Roles: []string{"t:a-planner"}, Team: team.port()},
		automator.Automator{ID: "t:bare", Team: bare.port()},
		automator.Automator{ID: "t:plain"})
	if err != nil {
		t.Fatal(err)
	}
	if infos := eng.Automators(); len(infos) != 3 || infos[0].ID != "t:bare" || !infos[0].Team || infos[1].ID != "t:flow" || !infos[1].Team || infos[2].Team {
		t.Fatalf("Automator 带上 team: %+v", infos)
	}
	tpl, err := eng.TeamTemplates(ctx, "t:flow")
	if err != nil || len(tpl.Templates) != 2 || tpl.Templates[1].Roles[3].Function != "" {
		t.Fatalf("可选的模板: %+v %v", tpl, err)
	}
	if raw, _ := json.Marshal(tpl.Templates[1].Skills); string(raw) != "[]" || !reflect.DeepEqual(tpl.Templates[0].Skills, []string{"recon"}) {
		t.Errorf("模板带的 Skill: %v, 没带的 %s", tpl.Templates[0].Skills, raw)
	}
	if got, err := eng.TeamSkills(ctx, "t:flow", "b"); err != nil || *got != (automator.TeamSkills{Template: "b", Dir: dir}) {
		t.Fatalf("模板 b 的 skills 目录: %+v %v", got, err)
	}
	if got, err := eng.TeamSkills(ctx, "t:flow", "a"); err != nil || *got != (automator.TeamSkills{}) {
		t.Fatalf("没有 skills 的模板: %+v %v", got, err)
	}
	if got, err := eng.TeamSkills(ctx, "t:bare", "b"); err != nil || got.Dir != "" {
		t.Fatalf("端口没有 Skills 时不报错: %+v %v", got, err)
	}
	if _, err := eng.TeamSkills(ctx, "t:flow", "rel"); !errors.Is(err, automator.ErrTeamCall) {
		t.Errorf("相对路径应报 ErrTeamCall: %v", err)
	}
	if _, err := eng.TeamTemplates(ctx, "t:plain"); !errors.Is(err, automator.ErrNoTeam) {
		t.Errorf("不支持团队模板的 Automator 没有模板: %v", err)
	}
	if _, err := eng.TeamSkills(ctx, "t:plain", "a"); !errors.Is(err, automator.ErrNoTeam) {
		t.Errorf("不支持团队模板: %v", err)
	}
	if _, err := eng.TeamSkills(ctx, "t:nope", "a"); !errors.Is(err, automator.ErrNotFound) {
		t.Errorf("没有这个 Automator: %v", err)
	}
	team.err = errors.New("插件挂了")
	if _, err := eng.TeamTemplates(ctx, "t:flow"); !errors.Is(err, automator.ErrTeamCall) || !strings.Contains(err.Error(), "插件挂了") {
		t.Errorf("插件报错: %v", err)
	}
	if _, err := eng.TeamSkills(ctx, "t:flow", "b"); !errors.Is(err, automator.ErrTeamCall) {
		t.Errorf("插件报错: %v", err)
	}
}

// teamProbe 是声明了团队模板的测试插件 tp: 两份模板的 Role 都登记, Automator flow 的 roles 列出它们.
type teamProbe struct{ team *fakeTeam }

func (p teamProbe) ID() string { return "tp" }

func (p teamProbe) Register(r *plugin.Registrar) error {
	var roles []string
	for _, tpl := range p.team.roster.Templates {
		for _, x := range tpl.Roles {
			r.AddRole(role.Role{Name: strings.TrimPrefix(x.Name, "tp:"), Prompt: "I work"})
			roles = append(roles, x.Name)
		}
	}
	r.AddAutomator(automator.Automator{ID: "flow", Roles: roles, Team: p.team.port()})
	return nil
}

// 同一工作空间自动拥有所有模板对应的团队; TeamTemplates 汇总实际跑过会话的 UsedBy, 在用的模板不能删除.
func TestWorkspaceTemplateTeamsAndUsedBy(t *testing.T) {
	st, ctx := setup(t), context.Background()
	team := &fakeTeam{roster: teamRoster("tp"), skills: map[string]automator.TeamSkills{}}
	h, eng := startWith(t, st, teamProbe{team}, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()

	list, err := eng.Teams(ctx, 7)
	if err != nil || len(list) != 2 || !list[0].HasTemplates || list[0].Template != "a" || list[1].Template != "b" {
		t.Fatalf("工作空间自动同步所有模板团队: %+v %v", list, err)
	}
	// 未使用 (无会话) 的模板 UsedBy 为空, 可在全局设置里删除.
	tpls, err := eng.TeamTemplates(ctx, "tp:flow")
	if err != nil || len(tpls.Templates[0].UsedBy) != 0 || len(tpls.Templates[1].UsedBy) != 0 {
		t.Fatalf("无会话时 UsedBy 为空: %+v %v", tpls, err)
	}
	ownedSession(t, h, list[0].ID, 7, "p", "tp:a-planner", "hi")
	tpls, err = eng.TeamTemplates(ctx, "tp:flow")
	if err != nil || !slices.Equal(tpls.Templates[0].UsedBy, []int64{7}) || len(tpls.Templates[1].UsedBy) != 0 {
		t.Fatalf("有会话后 UsedBy 汇总该工作空间: %+v %v", tpls, err)
	}
	_, err = eng.TeamTemplateCall(ctx, "tp:flow", "delete", map[string]any{"template": "a"})
	var keyed interface {
		ErrorKey() (string, map[string]any)
	}
	if !errors.Is(err, automator.ErrTemplateInUse) || !errors.As(err, &keyed) || slices.Contains(team.calls, "delete a") {
		t.Fatalf("在用的模板不交给插件删除: %v %v", err, team.calls)
	}
	if key, args := keyed.ErrorKey(); key != "team.templateInUse" || args["template"] != "a" || args["workspaces"] != "7" {
		t.Errorf("错误键与参数: %s %v", key, args)
	}
	if _, err := eng.TeamTemplateCall(ctx, "tp:flow", "delete", map[string]any{"template": "b"}); err != nil || !slices.Contains(team.calls, "delete b") {
		t.Fatalf("没有团队在用的模板交给插件删除: %v %v", err, team.calls)
	}
}

// Catalog and Teams cache team templates per locale, keep cache on read-only template.get,
// and invalidate cache on template mutations and PrepareReconfigure.
func TestCatalogCachesTeamTemplatesByLocaleAndClearsOnMutation(t *testing.T) {
	type localeKey struct{}
	withLoc := func(loc string) context.Context { return context.WithValue(context.Background(), localeKey{}, loc) }
	localeOf := func(ctx context.Context) string {
		v, _ := ctx.Value(localeKey{}).(string)
		return v
	}

	var mu sync.Mutex
	calls := 0
	port := &automator.TeamPort{
		Templates: func(ctx context.Context) (*automator.TeamTemplates, error) {
			mu.Lock()
			calls++
			mu.Unlock()
			loc := localeOf(ctx)
			label := "Default"
			if loc == "zh-CN" {
				label = "默认"
			}
			return &automator.TeamTemplates{
				Templates: []automator.TeamTemplate{{ID: "a", Label: label}},
			}, nil
		},
		Edit: func(_ context.Context, op string, _ map[string]any) (json.RawMessage, error) {
			return json.RawMessage(`{"ok":true}`), nil
		},
	}
	eng, err := automator.NewEngine(nil, nil, automator.Automator{ID: "c:flow", Team: port})
	if err != nil {
		t.Fatal(err)
	}
	eng.LocaleOf = localeOf

	if cat := eng.Catalog(withLoc("en")); len(cat) != 1 || cat[0].Name != "Default" {
		t.Fatalf("first en catalog: %+v", cat)
	}
	if cat := eng.Catalog(withLoc("en")); len(cat) != 1 || cat[0].Name != "Default" {
		t.Fatalf("second en catalog: %+v", cat)
	}
	if calls != 1 {
		t.Fatalf("expected 1 RPC for repeated en catalog, got %d", calls)
	}
	if cat := eng.Catalog(withLoc("zh-CN")); len(cat) != 1 || cat[0].Name != "默认" {
		t.Fatalf("zh-CN catalog: %+v", cat)
	}
	if calls != 2 {
		t.Fatalf("expected separate cache entry per locale (2 calls), got %d", calls)
	}
	if _, err := eng.TeamTemplateCall(withLoc("en"), "c:flow", "get", nil); err != nil {
		t.Fatal(err)
	}
	_ = eng.Catalog(withLoc("en"))
	if calls != 2 {
		t.Fatalf("read-only template.get should keep cache (2 calls), got %d", calls)
	}
	if _, err := eng.TeamTemplateCall(withLoc("en"), "c:flow", "save", nil); err != nil {
		t.Fatal(err)
	}
	_ = eng.Catalog(withLoc("en"))
	_ = eng.Catalog(withLoc("zh-CN"))
	if calls != 4 {
		t.Fatalf("mutating template.save should invalidate all locales (4 calls), got %d", calls)
	}
}

// Wake enqueues the wake event without synchronously calling OnTeamActive (which would re-enter plugin RPCs and deadlock).
// Broadcast wake (teamID=0) does not eagerly seed unused templates; targeted wake (teamID>0) triggers OnTeamActive on delivery.
func TestWakeDoesNotCallOnTeamActiveSynchronouslyAndTargetedWakeSeedsOnDelivery(t *testing.T) {
	st, ctx := setup(t), context.Background()
	team := &fakeTeam{roster: teamRoster("wk"), skills: map[string]automator.TeamSkills{}}
	woke := make(chan string, 4)
	seeded := make(chan string, 4)
	p := teamWakeProbe{team: team, woke: woke}
	h, eng := startWith(t, st, p, nil)
	defer func() { eng.Shutdown(ctx); h.Close(ctx) }()
	eng.OnTeamActive = func(_ context.Context, ws int64, aid, tpl string) {
		seeded <- fmt.Sprintf("%d:%s/%s", ws, aid, tpl)
	}
	teams, err := eng.Teams(ctx, 7)
	if err != nil || len(teams) != 2 {
		t.Fatalf("teams: %+v %v", teams, err)
	}

	// Broadcast wake (teamID=0, e.g. asset approval): never calls OnTeamActive synchronously or for unused templates.
	if err := eng.Wake(ctx, "wk:flow", 7, 0); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case <-woke:
		case <-time.After(3 * time.Second):
			t.Fatal("broadcast wake did not deliver to both teams")
		}
	}
	select {
	case s := <-seeded:
		t.Fatalf("broadcast wake should not seed unused templates, seeded %s", s)
	case <-time.After(100 * time.Millisecond):
	}

	// Targeted wake (teamID>0): does not block Wake, triggers OnTeamActive when delivered by the engine loop.
	if err := eng.Wake(ctx, "wk:flow", 7, teams[1].ID); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-seeded:
		if got != "7:wk:flow/b" {
			t.Fatalf("unexpected seeded team: %s", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("targeted wake did not trigger OnTeamActive on delivery")
	}
}

type teamWakeProbe struct {
	team *fakeTeam
	woke chan string
}

func (p teamWakeProbe) ID() string { return "wk" }
func (p teamWakeProbe) Register(r *plugin.Registrar) error {
	var roles []string
	for _, tpl := range p.team.roster.Templates {
		for _, x := range tpl.Roles {
			r.AddRole(role.Role{Name: strings.TrimPrefix(x.Name, "wk:"), Prompt: "I work"})
			roles = append(roles, x.Name)
		}
	}
	r.AddAutomator(automator.Automator{
		ID: "flow", Roles: roles, Team: p.team.port(),
		Rules: []automator.Rule{{Name: "wake", On: automator.OnWake(), Do: func(_ context.Context, s *automator.Scope, _ automator.Event) ([]automator.Action, error) {
			p.woke <- s.Team().Template
			return nil, nil
		}}},
	})
	return nil
}
