package skill

import (
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

func skillFS(files map[string]string) fstest.MapFS {
	out := fstest.MapFS{}
	for name, content := range files {
		out[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return out
}

// 别的工具写的 Skill 能直接用: 多行描述合成一行, 不认识的字段忽略, CRLF 也接受.
func TestLoadReadsTheStandardFormat(t *testing.T) {
	got, err := Load(skillFS(map[string]string{
		"skills/api-review/SKILL.md": "---\r\nname: api-review\r\ndescription: >\r\n  核对接口文档.\r\n  改完接口时使用.\r\nlicense: MIT\r\nallowed-tools: Bash\r\nmetadata:\r\n  version: \"1\"\r\n---\r\n\r\n# 步骤\r\n先列出接口.\r\n",
	}), "docs:", ScopePlugin)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %+v", got)
	}
	s := got[0]
	if s.Name != "docs:api-review" || s.Description != "核对接口文档. 改完接口时使用." || s.Scope != ScopePlugin {
		t.Errorf("元数据 = %+v", s)
	}
	if s.Body != "# 步骤\n先列出接口." {
		t.Errorf("正文 = %q", s.Body)
	}
}

// 开头带 BOM 的照常认; 结束的 --- 是最后一行 (后面没有换行) 时 frontmatter 是完整的, 缺的是正文.
func TestCheckFrontmatterEdges(t *testing.T) {
	if err := Check("a", "\xef\xbb\xbf---\nname: a\ndescription: d\n---\nbody"); err != nil {
		t.Fatalf("BOM: %v", err)
	}
	if err := Check("a", "---\nname: a\ndescription: d\n---"); err == nil || err.Error() != "the body is empty" {
		t.Fatalf("结束的 --- 在最后一行: %v", err)
	}
}

func TestLoadRejectsWhatTheStandardRejects(t *testing.T) {
	ok := "---\nname: a\ndescription: d\n---\nbody"
	cases := map[string]map[string]string{
		"一个也没有":               {"other/a/SKILL.md": ok},
		"name 与目录不同":          {"skills/b/SKILL.md": ok},
		"name 有大写":            {"skills/A/SKILL.md": "---\nname: A\ndescription: d\n---\nbody"},
		"连续连字符":               {"skills/a--b/SKILL.md": "---\nname: a--b\ndescription: d\n---\nbody"},
		"name 太长":             {"skills/" + strings.Repeat("a", 65) + "/SKILL.md": "---\nname: " + strings.Repeat("a", 65) + "\ndescription: d\n---\nbody"},
		"没有描述":                {"skills/a/SKILL.md": "---\nname: a\n---\nbody"},
		"描述太长":                {"skills/a/SKILL.md": "---\nname: a\ndescription: " + strings.Repeat("中", 1025) + "\n---\nbody"},
		"没有正文":                {"skills/a/SKILL.md": "---\nname: a\ndescription: d\n---\n  \n"},
		"没有 frontmatter":      {"skills/a/SKILL.md": "# 标题\n"},
		"frontmatter 没结束":     {"skills/a/SKILL.md": "---\nname: a\n"},
		"frontmatter 不是 YAML": {"skills/a/SKILL.md": "---\nname: [\n---\nbody"},
		"点名 Role":             {"skills/a/SKILL.md": "---\nname: a\ndescription: d\nroles: [worker]\n---\nbody"},
		"roles 是空的也不行":        {"skills/a/SKILL.md": "---\nname: a\ndescription: d\nroles:\n---\nbody"},
	}
	for name, files := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := Load(skillFS(files), "", ScopePlugin); err == nil {
				t.Fatalf("应该报错, 得到 %+v", got)
			}
		})
	}
}

// when_to_use 接在 description 后面进清单, 合起来超过 1536 个字符的截掉 (同 Claude Code); 只写连字符的 when-to-use 不认.
func TestListingAppendsWhenToUseAndCapsTheLength(t *testing.T) {
	got, err := Load(skillFS(map[string]string{
		"skills/a/SKILL.md": "---\nname: a\ndescription: 打对象级越权.\nwhen_to_use: >\n  有用户, 租户,\n  订单时.\n---\nbody",
		"skills/b/SKILL.md": "---\nname: b\ndescription: 只有描述.\nwhen-to-use: 不认\n---\nbody",
		"skills/c/SKILL.md": "---\nname: c\ndescription: " + strings.Repeat("长", 1000) + "\nwhen_to_use: " + strings.Repeat("短", 1000) + "\n---\nbody",
	}), "", ScopePlugin)
	if err != nil {
		t.Fatal(err)
	}
	listing := map[string]string{}
	for _, s := range got {
		listing[s.Name] = s.Listing()
	}
	if listing["a"] != "打对象级越权. 有用户, 租户, 订单时." {
		t.Errorf("a: %q", listing["a"])
	}
	if listing["b"] != "只有描述." {
		t.Errorf("b: %q", listing["b"])
	}
	if n := utf8.RuneCountInString(listing["c"]); n != maxListingLen || !strings.HasSuffix(listing["c"], "…") {
		t.Errorf("c: %d 个字符", n)
	}
}

func TestReadFileStaysInsideTheSkill(t *testing.T) {
	got, err := Load(skillFS(map[string]string{
		"skills/a/SKILL.md":            "---\nname: a\ndescription: d\n---\nbody",
		"skills/a/references/guide.md": "指南",
		"skills/a/references/logo.png": "\xff\xfe",
		"skills/b/SKILL.md":            "---\nname: b\ndescription: d\n---\n别的 Skill",
	}), "", ScopePlugin)
	if err != nil {
		t.Fatal(err)
	}
	a := got[0]
	if text, err := a.ReadFile("references/guide.md"); err != nil || text != "指南" {
		t.Errorf("参考文件 = %q %v", text, err)
	}
	for _, rel := range []string{"../b/SKILL.md", "/etc/passwd", "references/none.md", "references/logo.png", ""} {
		if text, err := a.ReadFile(rel); err == nil {
			t.Errorf("%q 应该读不到, 得到 %q", rel, text)
		}
	}
}

// 外部目录里一个坏文件不影响别的 Skill; 目录不存在算没有.
func TestScanSkipsBadSkills(t *testing.T) {
	got, errs := Scan(skillFS(map[string]string{
		"skills/good/SKILL.md": "---\nname: good\ndescription: d\n---\nbody",
		"skills/bad/SKILL.md":  "没有 frontmatter",
	}), "", ScopeGlobal)
	if len(got) != 1 || got[0].Name != "good" || got[0].Scope != ScopeGlobal {
		t.Fatalf("got %+v", got)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "skills/bad/SKILL.md") {
		t.Fatalf("errs = %v", errs)
	}
	if got, errs := Scan(skillFS(nil), "", ScopeGlobal); len(got) != 0 || len(errs) != 0 {
		t.Fatalf("空目录: %+v %v", got, errs)
	}
}

// 来源记着宿主机上的位置 (At) 时, 读出的 Skill 记下自己目录的绝对路径; 没记位置的为空.
func TestAtGivesEachSkillItsDirectory(t *testing.T) {
	fsys := skillFS(map[string]string{"skills/deploy/SKILL.md": "---\nname: deploy\ndescription: d\n---\nbody"})
	got, err := Load(At(fsys, "/home/u/.ocellus"), "", ScopeGlobal)
	if err != nil || len(got) != 1 || got[0].Dir != filepath.Join("/home/u/.ocellus", "skills", "deploy") {
		t.Fatalf("Dir: %+v %v", got, err)
	}
	if got, _ := Load(fsys, "", ScopeGlobal); got[0].Dir != "" {
		t.Fatalf("没记位置的来源没有 Dir: %q", got[0].Dir)
	}
	if At(nil, "/x") != nil {
		t.Fatal("没有来源时是 nil")
	}
}
