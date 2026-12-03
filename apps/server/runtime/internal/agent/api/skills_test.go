package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

func skillsHandler(t *testing.T) (*Handler, string) {
	t.Helper()
	root := t.TempDir()
	cat, _, err := plugin.AssembleWith(plugin.Options{ExternalSkills: os.DirFS(root)}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	return newHandler(t, Deps{Catalog: cat, SkillsDir: filepath.Join(root, "skills")}), filepath.Join(root, "skills")
}

type listedSkill struct {
	Name   string   `json:"name"`
	Scope  string   `json:"scope"`
	Plugin string   `json:"plugin"`
	Roles  []string `json:"roles"`
	Error  string   `json:"error"`
}

func listed(t *testing.T, h *Handler) map[string]listedSkill {
	t.Helper()
	var out struct {
		Data []listedSkill `json:"data"`
	}
	if err := json.Unmarshal(do(h, "GET", "/skills", "").Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	m := map[string]listedSkill{}
	for _, s := range out.Data {
		m[s.Name] = s
	}
	return m
}

func files(t *testing.T, h *Handler, name string) string {
	t.Helper()
	w := do(h, "GET", "/skills/"+name+"/files", "")
	var out struct {
		Data []string `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return strings.Join(out.Data, ",")
}

// 外部 Skill 可以新建, 编辑 (SKILL.md 按运行时的规则校验, 不合规不保存), 增删参考文件, 删除; 插件的只读.
func TestExternalSkillsAreEditableAndPluginSkillsAreReadOnly(t *testing.T) {
	h, dir := skillsHandler(t)

	if w := do(h, "POST", "/skills", `{"name":"review","description":"核对文档时使用"}`); w.Code != http.StatusOK {
		t.Fatalf("新建: %d %s", w.Code, w.Body.String())
	}
	if s := listed(t, h)["review"]; s.Scope != "global" || s.Plugin != "" || len(s.Roles) != 2 || s.Error != "" {
		t.Fatalf("新建的外部 Skill 要出现在清单里, 所有 Role 都看得到: %+v", s)
	}
	for body, want := range map[string]int{
		`{"name":"review","description":"x"}`:   http.StatusConflict,
		`{"name":"Bad_Name","description":"x"}`: http.StatusBadRequest,
		`{"name":"empty","description":" "}`:    http.StatusBadRequest,
	} {
		if w := do(h, "POST", "/skills", body); w.Code != want {
			t.Errorf("%s: %d, want %d", body, w.Code, want)
		}
	}

	before, _ := os.ReadFile(filepath.Join(dir, "review", "SKILL.md"))
	if w := do(h, "PUT", "/skills/review/file", `{"path":"SKILL.md","content":"---\nname: other\ndescription: d\n---\nbody"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("不合规的 SKILL.md 不保存: %d", w.Code)
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "review", "SKILL.md")); string(after) != string(before) {
		t.Fatal("被拒绝的保存不能改动文件")
	}
	if w := do(h, "PUT", "/skills/review/file", `{"path":"SKILL.md","content":"---\nname: review\ndescription: 新的描述\n---\n步骤"}`); w.Code != http.StatusOK {
		t.Fatalf("保存: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PUT", "/skills/review/file", `{"path":"references/a.md","content":"参考"}`); w.Code != http.StatusOK {
		t.Fatalf("参考文件: %d %s", w.Code, w.Body.String())
	}
	if got := files(t, h, "review"); got != "SKILL.md,references/a.md" {
		t.Fatalf("文件: %s", got)
	}
	if w := do(h, "GET", "/skills/review/file?path=references/a.md", ""); !strings.Contains(w.Body.String(), "参考") {
		t.Fatalf("读文件: %s", w.Body.String())
	}
	for _, p := range []string{"../p/x", "/etc/passwd", "a/../../b"} {
		if w := do(h, "PUT", "/skills/review/file", `{"path":"`+p+`","content":"x"}`); w.Code != http.StatusBadRequest {
			t.Errorf("%s 出了 Skill 的目录: %d", p, w.Code)
		}
	}

	// 插件的: 能看, 不能改
	if got := files(t, h, "p:listed"); got != "SKILL.md" {
		t.Fatalf("插件 Skill 的文件: %s", got)
	}
	if w := do(h, "GET", "/skills/p:listed/file", ""); !strings.Contains(w.Body.String(), "正文 listed") {
		t.Fatalf("读插件 Skill: %s", w.Body.String())
	}
	if w := do(h, "PUT", "/skills/p:listed/file", `{"path":"SKILL.md","content":"x"}`); w.Code != http.StatusConflict {
		t.Fatalf("插件 Skill 只读: %d", w.Code)
	}
	if w := do(h, "DELETE", "/skills/p:listed", ""); w.Code != http.StatusConflict {
		t.Fatalf("插件 Skill 不能删: %d", w.Code)
	}

	if w := do(h, "DELETE", "/skills/review/file?path=SKILL.md", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("SKILL.md 不能单独删: %d", w.Code)
	}
	if w := do(h, "DELETE", "/skills/review/file?path=references/a.md", ""); w.Code != http.StatusOK || files(t, h, "review") != "SKILL.md" {
		t.Fatalf("删参考文件: %d", w.Code)
	}
	if w := do(h, "DELETE", "/skills/review", ""); w.Code != http.StatusOK {
		t.Fatalf("删 Skill: %d", w.Code)
	}
	if w := do(h, "GET", "/skills/review/files", ""); w.Code != http.StatusNotFound {
		t.Fatalf("删掉之后不存在: %d", w.Code)
	}
}

// 磁盘上改坏了的外部 Skill (运行时跳过它) 也列出来, 带上原因; 在这里改好之后就是正常的.
func TestBrokenExternalSkillsAreListedSoTheyCanBeFixed(t *testing.T) {
	h, dir := skillsHandler(t)
	if err := os.MkdirAll(filepath.Join(dir, "bad"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bad", "SKILL.md"), []byte("no frontmatter"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s := listed(t, h)["bad"]; s.Scope != "global" || s.Error == "" {
		t.Fatalf("改坏了的要列出来, 带原因: %+v", s)
	}
	if w := do(h, "PUT", "/skills/bad/file", `{"path":"SKILL.md","content":"---\nname: bad\ndescription: 修好了\n---\n步骤"}`); w.Code != http.StatusOK {
		t.Fatalf("改好: %d %s", w.Code, w.Body.String())
	}
	if s := listed(t, h)["bad"]; s.Error != "" || s.Scope != "global" {
		t.Fatalf("改好之后是正常的外部 Skill: %+v", s)
	}
}

// 带 workspace_id 时列出这个工作空间里实际生效的一套: 插件的, 全局一级的, 加上它的项目一级的 (带 SKILL.md 的绝对路径), 同名时项目一级的盖过
// 全局一级的 (带 overrides, 被盖过的不列); 不带时只有插件的与全局一级的. 每项带 scope. 改坏了的项目一级 Skill 不生效, 不列.
func TestWorkspaceSkillsAreTheEffectiveSet(t *testing.T) {
	home, workspaces := t.TempDir(), t.TempDir()
	write := func(dir, name, desc string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, name), 0o755); err != nil {
			t.Fatal(err)
		}
		raw := "---\nname: " + name + "\ndescription: " + desc + "\n---\n正文"
		if desc == "" {
			raw = "没有 frontmatter"
		}
		if err := os.WriteFile(filepath.Join(dir, name, "SKILL.md"), []byte(raw), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(home, "skills"), "deploy", "全局的部署")
	write(filepath.Join(home, "skills"), "review", "全局的审查")
	project := filepath.Join(workspaces, "7", "skills")
	write(project, "deploy", "项目的部署")
	write(project, "runbook", "值班")
	write(project, "bad", "")
	cat, _, err := plugin.AssembleWith(plugin.Options{
		ExternalSkills: os.DirFS(home),
		ProjectSkills: func(id int64) fs.FS {
			dir := filepath.Join(workspaces, strconv.FormatInt(id, 10))
			return skill.At(os.DirFS(dir), dir)
		},
	}, builtinRegistry(t), skillPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Catalog: cat, SkillsDir: filepath.Join(home, "skills"), LookupWorkspace: func(_ context.Context, id int64) (automator.WorkspaceInfo, error) {
		return automator.WorkspaceInfo{Exists: id != 404}, nil
	}})
	type item struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Scope       string   `json:"scope"`
		Path        string   `json:"path"`
		Overrides   bool     `json:"overrides"`
		Plugin      string   `json:"plugin"`
		Roles       []string `json:"roles"`
	}
	list := func(query string) string {
		t.Helper()
		w := do(h, "GET", "/skills"+query, "")
		var out struct {
			Data []item `json:"data"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil || w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, w.Code, w.Body.String())
		}
		var lines []string
		for _, s := range out.Data {
			lines = append(lines, fmt.Sprintf("%s %s %s path=%s overrides=%v plugin=%s roles=%d", s.Name, s.Scope, s.Description, s.Path, s.Overrides, s.Plugin, len(s.Roles)))
		}
		return strings.Join(lines, "\n")
	}
	global := "deploy global 全局的部署 path= overrides=false plugin= roles=2\np:listed plugin 描述 path= overrides=false plugin=p roles=1\nreview global 全局的审查 path= overrides=false plugin= roles=2"
	if got := list(""); got != global {
		t.Errorf("不带 workspace_id 照旧:\n%s\nwant\n%s", got, global)
	}
	if got := list("?workspace_id=8"); got != global {
		t.Errorf("没有项目一级 Skill 的工作空间:\n%s", got)
	}
	want := "deploy project 项目的部署 path=" + filepath.Join(project, "deploy", "SKILL.md") + " overrides=true plugin= roles=2\n" +
		"p:listed plugin 描述 path= overrides=false plugin=p roles=1\n" +
		"review global 全局的审查 path= overrides=false plugin= roles=2\n" +
		"runbook project 值班 path=" + filepath.Join(project, "runbook", "SKILL.md") + " overrides=false plugin= roles=2"
	if got := list("?workspace_id=7"); got != want {
		t.Errorf("工作空间 7 实际生效的一套:\n%s\nwant\n%s", got, want)
	}
	for query, code := range map[string]int{"?workspace_id=abc": http.StatusBadRequest, "?workspace_id=0": http.StatusBadRequest, "?workspace_id=404": http.StatusNotFound} {
		if w := do(h, "GET", "/skills"+query, ""); w.Code != code {
			t.Errorf("%s: %d, want %d", query, w.Code, code)
		}
	}
}
