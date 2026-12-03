package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/agent/skill"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/agent/webfetch"
)

// registry 是装配需要的注册表 (BaseRole 引用内置工具).
func registry(t *testing.T) *tool.Registry {
	t.Helper()
	reg := tool.NewRegistry()
	if err := harness.RegisterBuiltins(reg); err != nil {
		t.Fatal(err)
	}
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	if err := webfetch.Register(reg, nil); err != nil {
		t.Fatal(err)
	}
	return reg
}

type automatorPlugin struct {
	name       string
	automators []automator.Automator
}

func (p automatorPlugin) ID() string { return p.name }
func (p automatorPlugin) Register(r *Registrar) error {
	for _, w := range p.automators {
		r.AddAutomator(w)
	}
	return nil
}

// Automator 的 id 必填且全局唯一; 声明里写短 id, 装配时加 `<plugin>:` 前缀 (同 Role), 展示名缺省同 id.
func TestAutomatorIDsAreQualifiedRequiredAndUnique(t *testing.T) {
	_, automators, err := AssembleWith(Options{}, registry(t), automatorPlugin{name: "a", automators: []automator.Automator{{ID: "flow"}, {ID: "other", Name: "展示名"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(automators) != 2 || automators[0].ID != "a:flow" || automators[0].Name != "a:flow" || automators[1].ID != "a:other" || automators[1].Name != "展示名" {
		t.Fatalf("automators = %+v", automators)
	}
	if _, _, err := AssembleWith(Options{}, registry(t), automatorPlugin{name: "a", automators: []automator.Automator{{Name: "no id"}}}); err == nil || !strings.Contains(err.Error(), "id") {
		t.Fatalf("缺 id 应报错: %v", err)
	}
	if _, _, err := AssembleWith(Options{}, registry(t), automatorPlugin{name: "a", automators: []automator.Automator{{ID: "x"}, {ID: "x"}}}); err == nil {
		t.Fatal("同一个 Plugin 里 id 重复应报错")
	}
	// 不同 Plugin 的短 id 相同不冲突 (完整 id 带 Plugin 名).
	if _, _, err := AssembleWith(Options{}, registry(t), automatorPlugin{name: "a", automators: []automator.Automator{{ID: "x"}}}, automatorPlugin{name: "b", automators: []automator.Automator{{ID: "x"}}}); err != nil {
		t.Fatal(err)
	}
}

type rolePlugin struct{ specs []role.Role }

func (p rolePlugin) ID() string { return "rp" }
func (p rolePlugin) Register(r *Registrar) error {
	for _, s := range p.specs {
		r.AddRole(s)
	}
	return nil
}

// 插件 Role 的名字同插件 id 的规则: 小写字母开头, 只用小写字母, 数字与连字符; 下划线与大写字母装配失败.
func TestRoleNamesUseHyphens(t *testing.T) {
	for name, ok := range map[string]bool{"expkit-author": true, "recon": true, "expkit_author": false, "Recon": false} {
		_, _, err := AssembleWith(Options{}, registry(t), rolePlugin{specs: []role.Role{{Name: name, Prompt: "p", Tools: []string{"Read"}}}})
		if (err == nil) != ok {
			t.Errorf("role %q: err = %v", name, err)
		}
	}
}

// Role 引用 SessionSpawn / SessionSpawn(a, b) 装配通过; SessionSpawn(...) 限定的 Role 要存在, 不存在时装配报错.
func TestSessionSpawnIsValidated(t *testing.T) {
	worker := role.Role{Name: "worker", Prompt: "w", Tools: []string{"Read"}}
	ok := func(tools ...string) error {
		_, _, err := AssembleWith(Options{}, registry(t), rolePlugin{specs: []role.Role{worker, {Name: "boss", Prompt: "b", Tools: tools}}})
		return err
	}
	if err := ok("SessionSpawn"); err != nil {
		t.Fatalf("SessionSpawn: %v", err)
	}
	if err := ok("SessionSpawn(rp:worker)"); err != nil {
		t.Fatalf("SessionSpawn(rp:worker): %v", err)
	}
	if err := ok("SessionSpawn(rp:nobody)"); err == nil || !strings.Contains(err.Error(), "SessionSpawn(...)") {
		t.Fatalf("限定了不存在的 Role 要报错: %v", err)
	}
	for _, valid := range []string{"ocellus.*", "mcp.*", "mcp.srv.*", "rp.*", "mcp__srv__echo"} {
		if err := ok(valid); err != nil {
			t.Errorf("合法工具组或 MCP 工具 %q 应通过装配: %v", valid, err)
		}
	}
	for _, invalid := range []string{".*", "mcp..*", "Bad.*", "mcp__only", "NoSuchTool"} {
		if err := ok(invalid); err == nil {
			t.Errorf("非法工具引用 %q 应装配失败", invalid)
		}
	}
}

type readWritePlugin struct {
	name  string
	short string
}

func (p readWritePlugin) ID() string { return p.name }
func (p readWritePlugin) Register(r *Registrar) error {
	r.AddTool(p.short, tool.Def{Description: "plugin read tool", ReadOnly: true, Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		return tool.Text("ok")
	}})
	r.AddTool("write_only", tool.Def{Description: "plugin write tool", Call: func(context.Context, tool.Env, json.RawMessage) tool.Result {
		return tool.Text("ok")
	}})
	return nil
}

func TestBaseRoleInheritsOnlyReadTools(t *testing.T) {
	cat, _, err := AssembleWith(Options{}, registry(t), readWritePlugin{name: "one", short: "first"}, readWritePlugin{name: "two", short: "second"})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := cat.Role(role.BaseName)
	for _, name := range []string{"one__first", "two__second"} {
		if !slices.Contains(base.Tools, name) {
			t.Errorf("BaseRole 缺少只读插件工具 %s: %v", name, base.Tools)
		}
	}
	for _, name := range []string{"one__write_only", "two__write_only"} {
		if slices.Contains(base.Tools, name) {
			t.Errorf("BaseRole 不应继承写工具 %s: %v", name, base.Tools)
		}
	}
}

type named string

func (n named) ID() string { return string(n) }
func (n named) Register(r *Registrar) error {
	r.AddRole(role.Role{Name: "worker", Prompt: "w"})
	return nil
}

// 不重名的 Plugin 照常装配出 Role; 重名在装配时报错并指出名字.
func TestPluginsAreAssembledAndDuplicateNamesFailAtAssembly(t *testing.T) {
	cat, _, err := AssembleWith(Options{}, registry(t), named("acme"), named("globex"))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"acme:worker", "globex:worker"} {
		if _, ok := cat.Role(name); !ok {
			t.Errorf("缺少 Role %s", name)
		}
	}
	if _, _, err := AssembleWith(Options{}, registry(t), named("acme"), named("globex"), named("acme")); err == nil || !strings.Contains(err.Error(), "duplicate") || !strings.Contains(err.Error(), "acme") {
		t.Fatalf("重名应在装配时报错并指出名字: %v", err)
	}
}

type skillPlugin struct {
	name  string
	local fstest.MapFS
	more  fstest.MapFS // 再声明一批
	role  []string
}

func (p skillPlugin) ID() string { return p.name }
func (p skillPlugin) Register(r *Registrar) error {
	if p.local != nil {
		r.AddSkills(p.local)
	}
	if p.more != nil {
		r.AddSkills(p.more)
	}
	r.AddRole(role.Role{Name: "worker", Skills: p.role})
	return nil
}

func oneSkill(name string) fstest.MapFS {
	return fstest.MapFS{"skills/" + name + "/SKILL.md": &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: d\n---\nbody")}}
}

// 全局 Skill (外部的) 所有 Role 都看得到, 插件的要在 Role 里列出; 插件的名字带 Plugin 前缀.
func TestSkillVisibilityFollowsTheRole(t *testing.T) {
	cat, _, err := AssembleWith(Options{ExternalSkills: oneSkill("everyone")}, registry(t),
		skillPlugin{name: "a", local: oneSkill("listed"), role: []string{"a:listed"}},
		skillPlugin{name: "b", local: oneSkill("private")})
	if err != nil {
		t.Fatal(err)
	}
	names := func(r *role.Role) string {
		var out []string
		for _, s := range cat.SkillsFor(r, 0) {
			out = append(out, s.Name)
		}
		return strings.Join(out, ",")
	}
	worker, _ := cat.Role("a:worker")
	if got := names(worker); got != "a:listed,everyone" {
		t.Errorf("a:worker 看到 %q", got)
	}
	other, _ := cat.Role("b:worker")
	if got := names(other); got != "everyone" {
		t.Errorf("b:worker 看到 %q", got)
	}
	base, _ := cat.Role(role.BaseName)
	if got := names(base); got != "everyone" {
		t.Errorf("BaseRole 看到 %q", got)
	}
	if len(cat.Skills()) != 3 {
		t.Errorf("目录 = %+v", cat.Skills())
	}
}

func TestBadSkillsFailAtStartup(t *testing.T) {
	bad := fstest.MapFS{"skills/x/SKILL.md": &fstest.MapFile{Data: []byte("没有 frontmatter")}}
	cases := map[string]Plugin{
		"Role 引用不存在的 Skill": skillPlugin{name: "a", role: []string{"a:none"}},
		"Skill 重名":          skillPlugin{name: "a", local: oneSkill("x"), more: oneSkill("x")},
		"Skill 不合规":         skillPlugin{name: "a", local: bad},
	}
	for name, p := range cases {
		t.Run(name, func(t *testing.T) {
			if _, _, err := AssembleWith(Options{}, registry(t), p); err == nil {
				t.Fatal("应该启动失败")
			}
		})
	}
}

// 项目一级的 Skill 在工作空间目录的 skills/: 只在那个工作空间里看得到, 工作空间里的 Role 都看得到; 与全局一级的同名时用项目一级的
// (范围小的优先). 同全局一级的每次读盘, 坏文件跳过; 不进 Skills (控制台的全局清单).
func TestProjectSkillsBelongToTheirWorkspace(t *testing.T) {
	skillFile := func(name, description string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: " + description + "\n---\nbody")}
	}
	global := fstest.MapFS{"skills/shared/SKILL.md": skillFile("shared", "全局")}
	ws7 := fstest.MapFS{"skills/shared/SKILL.md": skillFile("shared", "项目"), "skills/local/SKILL.md": skillFile("local", "项目")}
	asked := []int64{}
	cat, _, err := AssembleWith(Options{ExternalSkills: global, ProjectSkills: func(id int64) fs.FS {
		asked = append(asked, id)
		if id == 7 {
			return skill.At(ws7, "/ocellus/workspaces/7")
		}
		return fstest.MapFS{}
	}}, registry(t), skillPlugin{name: "a", local: oneSkill("listed"), role: []string{"a:listed"}})
	if err != nil {
		t.Fatal(err)
	}
	worker, _ := cat.Role("a:worker")
	base, _ := cat.Role(role.BaseName)
	seen := func(r *role.Role, workspaceID int64) string {
		var out []string
		for _, s := range cat.SkillsFor(r, workspaceID) {
			out = append(out, s.Name+"="+s.Description)
		}
		return strings.Join(out, ",")
	}
	for _, c := range []struct {
		r    *role.Role
		ws   int64
		want string
	}{
		{worker, 7, "a:listed=d,local=项目,shared=项目"},
		{base, 7, "local=项目,shared=项目"},
		{worker, 8, "a:listed=d,shared=全局"},
		{base, 0, "shared=全局"},
	} {
		if got := seen(c.r, c.ws); got != c.want {
			t.Errorf("%s 在工作空间 %d 看到 %q, 应为 %q", c.r.Name, c.ws, got, c.want)
		}
	}
	if slices.Contains(asked, 0) {
		t.Errorf("没有工作空间时不读项目一级的: %v", asked)
	}
	for _, s := range cat.SkillsFor(base, 7) {
		if s.Scope != skill.ScopeProject || s.Dir != filepath.Join("/ocellus/workspaces/7", "skills", s.Name) {
			t.Errorf("项目一级的 Skill 在工作空间目录的 skills/ 里: %+v %q", s, s.Dir)
		}
	}
	if s := cat.SkillsFor(base, 8)[0]; s.Scope != skill.ScopeGlobal || s.Dir != "" {
		t.Errorf("全局一级的不在工作空间目录里: %+v", s)
	}
	if got := len(cat.Skills()); got != 2 {
		t.Errorf("全局清单不含项目一级的: %+v", cat.Skills())
	}

	delete(ws7, "skills/shared/SKILL.md")
	ws7["skills/bad/SKILL.md"] = &fstest.MapFile{Data: []byte("没有 frontmatter")}
	if got := seen(base, 7); got != "local=项目,shared=全局" {
		t.Errorf("删掉项目一级的之后回到全局一级的, 坏文件跳过: %q", got)
	}
}

// 外部 Skill 不用重启: 增删改下一次读取就生效, 坏文件跳过, 都是全局的, 名字不带前缀.
func TestExternalSkillsFollowTheDirectory(t *testing.T) {
	dir := fstest.MapFS{}
	write := func(name, description string) {
		dir["skills/"+name+"/SKILL.md"] = &fstest.MapFile{Data: []byte("---\nname: " + name + "\ndescription: " + description + "\n---\nbody")}
	}
	cat, _, err := AssembleWith(Options{ExternalSkills: dir}, registry(t), skillPlugin{name: "a", local: oneSkill("listed"), role: []string{"a:listed"}})
	if err != nil {
		t.Fatal(err)
	}
	worker, _ := cat.Role("a:worker")
	base, _ := cat.Role(role.BaseName)
	seen := func(r *role.Role) string {
		var out []string
		for _, s := range cat.SkillsFor(r, 0) {
			out = append(out, s.Name+"="+s.Description)
		}
		return strings.Join(out, ",")
	}
	if got := seen(base); got != "" {
		t.Fatalf("空目录: BaseRole 看到 %q", got)
	}

	write("review", "v1")
	if got := seen(base); got != "review=v1" {
		t.Fatalf("新增后 BaseRole 看到 %q", got)
	}
	if got := seen(worker); got != "a:listed=d,review=v1" {
		t.Fatalf("新增后 a:worker 看到 %q", got)
	}
	var external []string
	for _, s := range cat.Skills() {
		if s.Scope != contrib.SkillScopePlugin {
			external = append(external, s.Name)
		}
	}
	if strings.Join(external, ",") != "review" {
		t.Fatalf("外部 Skill = %v", external)
	}

	write("review", "v2")
	dir["skills/bad/SKILL.md"] = &fstest.MapFile{Data: []byte("没有 frontmatter")}
	if got := seen(base); got != "review=v2" {
		t.Fatalf("修改后 BaseRole 看到 %q", got)
	}

	delete(dir, "skills/review/SKILL.md")
	if got := seen(base); got != "" {
		t.Fatalf("删除后 BaseRole 看到 %q", got)
	}
}

// httpPlugin 注册一段路由.
type httpPlugin struct{}

func (httpPlugin) ID() string { return "hp" }
func (httpPlugin) Register(r *Registrar) error {
	r.HandlePlugin("GET", "ping", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("pong")) })
	return nil
}

// 插件注册的路由挂在 /plugins/<插件>/ 下, 能挂载到 HTTP mux 上.
func TestPluginRegistersHTTPRoutes(t *testing.T) {
	cat, _, err := AssembleWith(Options{}, registry(t), httpPlugin{})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/", cat)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/plugins/hp/ping", nil))
	if rec.Code != http.StatusOK || rec.Body.String() != "pong" {
		t.Fatalf("路由未正确挂载: %d %q", rec.Code, rec.Body.String())
	}
}

type panePlugin struct{ name string }

func (p panePlugin) ID() string { return p.name }
func (p panePlugin) Register(r *Registrar) error {
	r.panes = append(r.panes, contrib.Pane{Plugin: r.plugin, Key: "graph", Label: contrib.TextOf("关联链")})
	return nil
}

// 插件 id 小写字母开头, 只有小写字母, 数字与连字符; 装配按 ValidID 校验 (上传安装也用它, 见 Manager.install).
func TestValidIDIsTheAssemblyRule(t *testing.T) {
	for id, want := range map[string]bool{
		"motive": true, "a": true, "my-plugin2": true,
		"": false, "1abc": false, "my_plugin": false, "Demo": false, "-abc": false, "a.b": false,
	} {
		if got := ValidID(id); got != want {
			t.Errorf("ValidID(%q) = %v, want %v", id, got, want)
		}
		if _, _, err := AssembleWith(Options{}, registry(t), panePlugin{name: id}); (err == nil) != want {
			t.Errorf("装配插件 %q: err = %v, 应与 ValidID 一致", id, err)
		}
	}
}

// 分区在 URL 里用 <plugin>/<key>, 所以同一个 key 只在同一插件内唯一不够:
// 两个插件都叫 graph, 前端靠 key 认不出是谁声明的.
func TestPanesAreKeyedByPluginAndKey(t *testing.T) {
	if _, _, err := AssembleWith(Options{}, registry(t), panePlugin{name: "a"}, panePlugin{name: "b"}); err != nil {
		t.Fatalf("不同插件用同一个 key 不该冲突: %v", err)
	}
	cat, _, err := AssembleWith(Options{}, registry(t), panePlugin{name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	panes := cat.Panes()
	if len(panes) != 1 || panes[0].Plugin != "a" || panes[0].Key != "graph" {
		t.Fatalf("panes = %+v", panes)
	}
}

// mentionPlugin 登记引用种类 (kinds 是短名): 检索给出一条, 键里写着工作空间, 查询与条数; 按键读给出名字.
type mentionPlugin struct {
	name  string
	kinds []string
}

func (p mentionPlugin) ID() string { return p.name }
func (p mentionPlugin) Register(r *Registrar) error {
	for _, k := range p.kinds {
		r.AddMention(contrib.MentionKind{
			Kind: k,
			Search: func(_ context.Context, workspaceID int64, query string, limit int) ([]contrib.MentionItem, error) {
				return []contrib.MentionItem{{Key: fmt.Sprintf("%d-%s-%d", workspaceID, query, limit), Label: "条目"}}, nil
			},
			Resolve: func(_ context.Context, _ int64, keys []string) (map[string]*contrib.MentionEntry, error) {
				out := map[string]*contrib.MentionEntry{}
				for _, key := range keys {
					out[key] = &contrib.MentionEntry{MentionItem: contrib.MentionItem{Key: key, Label: "条目 " + key}}
				}
				return out, nil
			},
		})
	}
	return nil
}

// rawMention 原样登记一种引用 (用来缺接口, 指向没声明的视图); 另外声明一个视图 "detail".
type rawMention struct{ m contrib.MentionKind }

func (p rawMention) ID() string { return "raw" }
func (p rawMention) Register(r *Registrar) error {
	r.views = append(r.views, contrib.ViewInfo{Plugin: r.plugin, Key: "detail", Label: contrib.TextOf("详情")})
	r.AddMention(p.m)
	return nil
}

// 插件登记的引用种类: 完整名带插件前缀 (<插件>/<短名>), 名字缺省同短名, 按完整名取得到且带着两个接口;
// 短名写错, 重复, 缺接口都在装配时报错.
func TestMentionKindsAreQualifiedAndValidated(t *testing.T) {
	cat, _, err := AssembleWith(Options{}, registry(t), mentionPlugin{name: "kit", kinds: []string{"finding", "fact"}})
	if err != nil {
		t.Fatal(err)
	}
	ms := cat.Mentions()
	if len(ms) != 2 || ms[0].Kind != "kit/finding" || ms[0].Plugin != "kit" || ms[0].Label.Default() != "finding" || ms[1].Kind != "kit/fact" {
		t.Fatalf("mentions = %+v", ms)
	}
	k, ok := cat.Mention("kit/fact")
	if !ok {
		t.Fatal("按完整名取得到")
	}
	if items, err := k.Search(context.Background(), 7, "q", 3); err != nil || len(items) != 1 || items[0].Key != "7-q-3" {
		t.Fatalf("检索带着工作空间, 查询与条数: %+v %v", items, err)
	}
	if _, ok := cat.Mention("fact"); ok {
		t.Fatal("短名取不到: 引用原文里写的是完整名")
	}
	search := func(context.Context, int64, string, int) ([]contrib.MentionItem, error) { return nil, nil }
	resolve := func(context.Context, int64, []string) (map[string]*contrib.MentionEntry, error) { return nil, nil }
	for name, bad := range map[string]Plugin{
		"大写":     mentionPlugin{name: "kit", kinds: []string{"Finding"}},
		"斜杠":     mentionPlugin{name: "kit", kinds: []string{"a/b"}},
		"重复":     mentionPlugin{name: "kit", kinds: []string{"x", "x"}},
		"缺读取":    rawMention{contrib.MentionKind{Kind: "x", Search: search}},
		"没声明的视图": rawMention{contrib.MentionKind{Kind: "x", Search: search, Resolve: resolve, View: "nope"}},
	} {
		if _, _, err := AssembleWith(Options{}, registry(t), bad); err == nil {
			t.Errorf("%s: 装配应报错", name)
		}
	}
	viewed, _, err := AssembleWith(Options{}, registry(t), rawMention{contrib.MentionKind{Kind: "x", Search: search, Resolve: resolve, View: "detail"}})
	if m, _ := viewed.Mention("raw/x"); err != nil || m.View != "detail" {
		t.Fatalf("点开的视图是同插件声明过的: %+v %v", m, err)
	}
}

// 引用种类的 pattern 可省, 写了原样留在目录里 (宿主不解释); 不以 ^ 开头, 不以 $ 结尾, 不能编译成正则的装配失败, 报错指出种类.
func TestMentionPatternIsKeptAndValidated(t *testing.T) {
	search := func(context.Context, int64, string, int) ([]contrib.MentionItem, error) { return nil, nil }
	resolve := func(context.Context, int64, []string) (map[string]*contrib.MentionEntry, error) { return nil, nil }
	kind := func(pattern string) Plugin {
		return rawMention{contrib.MentionKind{Kind: "ref", Search: search, Resolve: resolve, Pattern: pattern}}
	}
	cat, _, err := AssembleWith(Options{}, registry(t), kind(`^[gn][1-9][0-9]*$`))
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := cat.Mention("raw/ref"); m.Pattern != `^[gn][1-9][0-9]*$` {
		t.Fatalf("pattern 原样留在目录里: %+v", m)
	}
	for _, bad := range []string{`[gn][0-9]+$`, `^[gn][0-9]+`, `^[gn$`} {
		if _, _, err := AssembleWith(Options{}, registry(t), kind(bad)); err == nil || !strings.Contains(err.Error(), `mention kind "ref": invalid pattern`) {
			t.Errorf("pattern %q 应装配失败并指出种类: %v", bad, err)
		}
	}
}

// scopeProbe 记下装配时拿到的 Registrar, 声明一个 Automator flow.
type scopeProbe struct{ r *Registrar }

func (p *scopeProbe) ID() string { return "probe" }
func (p *scopeProbe) Register(r *Registrar) error {
	p.r = r
	r.AddAutomator(automator.Automator{ID: "flow"})
	return nil
}

// scopeHost 是只给工作空间视图的插件端口 (别的方法这里用不到).
type scopeHost struct {
	contrib.Host
	scope func(ws, teamID int64, id string) *automator.Scope
}

func (h scopeHost) Scope(ws, teamID int64, id string) (*automator.Scope, error) {
	return h.scope(ws, teamID, id), nil
}

// Registrar.Scope 把调用所在的工作空间, 团队 id 与本插件 Automator 的完整 id 交给装配根的端口 (同 Automator 规则读到的 Scope);
// Automator 不是本插件声明的, 没有工作空间都报错.
func TestRegistrarScopeHandsOutTheWorkspaceView(t *testing.T) {
	eng, err := automator.NewEngine(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var gotID string
	p := &scopeProbe{}
	opts := Options{Host: scopeHost{scope: func(ws, teamID int64, id string) *automator.Scope { gotID = id; return eng.ScopeOf(ws, teamID, id) }}}
	if _, _, err := AssembleWith(opts, registry(t), p); err != nil {
		t.Fatal(err)
	}
	s, err := p.r.Scope(7, 0, "flow")
	if err != nil || s.Team().WorkspaceID != 7 || gotID != "probe:flow" {
		t.Fatalf("工作空间 7 的视图, Automator 是完整 id: %v %q %v", s, gotID, err)
	}
	if s, err := p.r.Scope(7, 0, ""); err != nil || gotID != "" || s.Team().WorkspaceID != 7 {
		t.Fatalf("不给 Automator: %v %q", err, gotID)
	}
	if _, err := p.r.Scope(7, 0, "other"); err == nil || !strings.Contains(err.Error(), "other") {
		t.Fatalf("不是本插件的 Automator: %v", err)
	}
	if _, err := p.r.Scope(0, 0, "flow"); err == nil {
		t.Fatal("没有工作空间要报错")
	}
}
