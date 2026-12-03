package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// 团队模板带的 Skill 增量种进工作空间: 每个 (automator_id, template) 组合只种一次; 已有同名项目 Skill 不覆盖.

type seedTeam struct {
	skills map[string]string
}

func (p *seedTeam) ID() string { return "kit" }

func (p *seedTeam) Register(r *plugin.Registrar) error {
	r.AddRole(role.Role{Name: "worker", Prompt: "w"})
	r.AddAutomator(automator.Automator{ID: "flow",
		Rules: []automator.Rule{{Name: "wake", On: automator.OnWake(), Do: func(context.Context, *automator.Scope, automator.Event) ([]automator.Action, error) { return nil, nil }}},
		Team: &automator.TeamPort{
			Templates: func(context.Context) (*automator.TeamTemplates, error) {
				return &automator.TeamTemplates{
					Templates: []automator.TeamTemplate{{ID: "a"}, {ID: "b"}, {ID: "c"}},
				}, nil
			},
			Skills: func(_ context.Context, template string) (*automator.TeamSkills, error) {
				return &automator.TeamSkills{Template: template, Dir: p.skills[template]}, nil
			},
		}})
	return nil
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func skillMD(name, description, body string) string {
	return "---\nname: " + name + "\ndescription: " + description + "\n---\n" + body
}

// newSeedModule 装配带 seedTeam 的模块: 模板 a 带 Skill deploy (带脚本) 与 review, 另有名字不合规的与没有 SKILL.md 的子目录;
// b 带 other; 运行时目录里有全局一级的 review. 编号不小于 3 的工作空间都在.
func newSeedModule(t *testing.T) (*Module, *seedTeam) {
	t.Helper()
	db := openTestDB(t)
	home, templates := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(templates, "a/skills/deploy/SKILL.md"), skillMD("deploy", "模板的部署", "跑 scripts/run.sh"), 0o644)
	writeFile(t, filepath.Join(templates, "a/skills/deploy/scripts/run.sh"), "echo deployed\n", 0o755)
	writeFile(t, filepath.Join(templates, "a/skills/review/SKILL.md"), skillMD("review", "模板的审查", "审查"), 0o644)
	writeFile(t, filepath.Join(templates, "a/skills/Bad_Name/SKILL.md"), skillMD("bad", "d", "b"), 0o644)
	writeFile(t, filepath.Join(templates, "a/skills/notes/readme.md"), "不是 Skill", 0o644)
	writeFile(t, filepath.Join(templates, "b/skills/other/SKILL.md"), skillMD("other", "另一个模板的", "正文"), 0o644)
	writeFile(t, filepath.Join(home, "skills/review/SKILL.md"), skillMD("review", "全局的审查", "审查"), 0o644)
	team := &seedTeam{skills: map[string]string{
		"a": filepath.Join(templates, "a/skills"), "b": filepath.Join(templates, "b/skills"),
	}}
	cfg := &config.Config{SecretKey: make([]byte, 32), Home: home}
	m, err := New(context.Background(), Deps{DB: db, Config: cfg, Source: plugin.NewSource([]plugin.Plugin{team}, nil),
		LookupWorkspace: func(_ context.Context, id int64) (WorkspaceInfo, error) {
			return WorkspaceInfo{Exists: id >= 3}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close(context.Background()) })
	return m, team
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func assertEmptyProjectSkills(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, skill.ProjectDir))
	if err != nil || len(entries) != 0 {
		t.Fatalf("项目 Skill 目录应当为空: %v %v", entries, err)
	}
}

// seededTemplates 读工作空间目录的 skills-seeded 记下的模板; 没有这个文件时为 nil.
func seededTemplates(t *testing.T, m *Module, ws int64) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.Workspaces.OcellusDir(ws), skillsSeeded))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var rec seedRecord
	if err := json.Unmarshal(raw, &rec); err != nil || rec.SeededAt.IsZero() {
		t.Fatalf("%s 写着模板与时间: %s %v", skillsSeeded, raw, err)
	}
	return rec.Templates
}

func useTemplateTeam(t *testing.T, m *Module, ws int64, template string) {
	t.Helper()
	ctx := context.Background()
	teamOf(t, m, ws, "kit:flow", template)
	m.Engine.OnTeamActive(ctx, ws, "kit:flow", template)
}

// 首次向带模板的团队发布目标或任务时建出目录, 种下模板带的 Skill (参考文件与脚本一起, 脚本照样能执行; 名字不合规的与没有 SKILL.md 的子目录不拷), 记下种过.
// 它们是这个工作空间里项目一级的 Skill: 与全局一级的同名时盖过它, 别的工作空间看不到.
// 同工作空间再向另一个模板团队发布时增量补种新模板的 Skill; 删了 skills/ 后再发同一个模板不重种.
func TestCreatingTeamsSeedsTemplateSkillsIncrementally(t *testing.T) {
	m, _ := newSeedModule(t)
	dir := m.Workspaces.OcellusDir(7)
	if exists(dir) {
		t.Fatal("建工作空间不建目录")
	}
	useTemplateTeam(t, m, 7, "a")
	for _, rel := range []string{"deploy/SKILL.md", "deploy/scripts/run.sh", "review/SKILL.md"} {
		if !exists(filepath.Join(dir, "skills", rel)) {
			t.Errorf("首次向模板团队发目标时种下 %s", rel)
		}
	}
	for _, rel := range []string{"Bad_Name", "notes", "other"} {
		if exists(filepath.Join(dir, "skills", rel)) {
			t.Errorf("%s 不该种", rel)
		}
	}
	if st, err := os.Stat(filepath.Join(dir, "skills/deploy/scripts/run.sh")); err != nil || st.Mode().Perm()&0o100 == 0 {
		t.Errorf("脚本照样能执行: %v %v", st, err)
	}
	if got := seededTemplates(t, m, 7); len(got) != 1 || got["kit:flow/a"] != "a" {
		t.Fatalf("记下种过 (automator/template 与时间): %v", got)
	}

	base, _ := m.Catalog.Role(role.BaseName)
	visible := func(ws int64) map[string]skill.Skill {
		out := map[string]skill.Skill{}
		for _, s := range m.Catalog.SkillsFor(base, ws) {
			out[s.Name] = s
		}
		return out
	}
	in7 := visible(7)
	if s := in7["review"]; s.Scope != skill.ScopeProject || s.Description != "模板的审查" {
		t.Errorf("项目一级的 review 盖过全局一级的: %+v", s)
	}
	deploy := in7["deploy"]
	if deploy.Dir != filepath.Join(dir, "skills", "deploy") || !exists(filepath.Join(deploy.Dir, "scripts/run.sh")) {
		t.Errorf("参考文件在工作空间目录的 %q 下", deploy.Dir)
	}
	if text, err := deploy.ReadFile("scripts/run.sh"); err != nil || text != "echo deployed\n" {
		t.Errorf("Skill 工具的 file 照常读参考文件: %q %v", text, err)
	}
	if in8 := visible(8); in8["review"].Description != "全局的审查" || in8["deploy"].Name != "" {
		t.Errorf("别的工作空间只有全局一级的: %+v", in8)
	}

	// 同工作空间再向模板 b 的团队发目标: 增量补种 other.
	useTemplateTeam(t, m, 7, "b")
	if !exists(filepath.Join(dir, "skills/other/SKILL.md")) || seededTemplates(t, m, 7)["kit:flow/b"] != "b" {
		t.Fatalf("增量补种模板 b: %v", seededTemplates(t, m, 7))
	}

	// 删了 skills/ 后再向同一个模板发目标不重种.
	if err := os.RemoveAll(filepath.Join(dir, "skills")); err != nil {
		t.Fatal(err)
	}
	useTemplateTeam(t, m, 7, "a")
	if exists(filepath.Join(dir, "skills/deploy/SKILL.md")) {
		t.Fatal("已种过的模板不重种")
	}
	if seededTemplates(t, m, 7)["kit:flow/a"] != "a" {
		t.Error("不改种过的记录, 不恢复删除的 Skill")
	}
}

// 建目录本身不种全部模板; 首次向模板团队发任务/目标时种下该模板的 Skill; 已有同名 Skill 不覆盖.
func TestSkillsAreSeededOnDirCreationAndNeverOverwriteExisting(t *testing.T) {
	m, _ := newSeedModule(t)

	dir9 := m.Workspaces.OcellusDir(9)
	if err := m.Workspaces.EnsureDir(9); err != nil {
		t.Fatal(err)
	}
	assertEmptyProjectSkills(t, dir9)
	if exists(filepath.Join(dir9, skillsSeeded)) {
		t.Fatal("仅建目录不种模板 Skill, 也不记")
	}
	useTemplateTeam(t, m, 9, "a")
	if !exists(filepath.Join(dir9, "skills/deploy/SKILL.md")) || seededTemplates(t, m, 9)["kit:flow/a"] != "a" {
		t.Fatal("向模板团队发目标时种下该模板")
	}

	dir10 := m.Workspaces.OcellusDir(10)
	own := skillMD("deploy", "自己写的部署", "我的步骤")
	writeFile(t, filepath.Join(dir10, "skills/deploy/SKILL.md"), own, 0o644)
	useTemplateTeam(t, m, 10, "a")
	if raw, _ := os.ReadFile(filepath.Join(dir10, "skills/deploy/SKILL.md")); string(raw) != own {
		t.Errorf("已有的同名 Skill 不覆盖: %s", raw)
	}
	if exists(filepath.Join(dir10, "skills/deploy/scripts")) || !exists(filepath.Join(dir10, "skills/review/SKILL.md")) {
		t.Error("同名的整个跳过, 别的照种")
	}
	if seededTemplates(t, m, 10)["kit:flow/a"] != "a" {
		t.Error("已有的工作空间向模板团队发目标时种")
	}
}

// 会话能改工作空间目录里的文件: skills 换成指向工作空间目录外面的链接时, 种不进去 (发目标照样成功), 外面的 Skill 也读不出来.
func TestSeedingAndProjectSkillsStayInsideTheWorkspace(t *testing.T) {
	m, _ := newSeedModule(t)
	outside := t.TempDir()
	writeFile(t, filepath.Join(outside, "skills/leak/SKILL.md"), skillMD("leak", "外面的", "机密"), 0o644)
	dir := m.Workspaces.OcellusDir(11)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "skills"), filepath.Join(dir, "skills")); err != nil {
		t.Fatal(err)
	}
	useTemplateTeam(t, m, 11, "a")
	for _, rel := range []string{"skills/deploy", "skills-seeded"} {
		if exists(filepath.Join(outside, rel)) {
			t.Errorf("种到了工作空间外面: %s", rel)
		}
	}
	base, _ := m.Catalog.Role(role.BaseName)
	for _, s := range m.Catalog.SkillsFor(base, 11) {
		if s.Name == "leak" {
			t.Fatal("读到了工作空间外面的 Skill")
		}
	}
}
