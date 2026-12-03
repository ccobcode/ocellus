package plugin

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"

	"github.com/ccobcode/ocellus/runtime/internal/agent/automator"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
)

// 清单里声明了 team 的 Automator 带上团队端口: team.templates 与 team.skills (按模板查询);
// 这个插件另回答 role.layers: Role 写完整名, 带着工作空间与可选模板, 只认依次的 function, expert 两层. 不属于插件的 Role 与没有登记分层的插件没有这几层.
// 插件关掉后不再调用它.
func TestTeamAndRoleLayersCallTheSidecar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"kit","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
const roster = [{id:'a',label:'A',description:'甲',roles:[{name:'kit:worker',function:'planner',description:'干活',lifecycle:'resident'}],skills:['recon']}];
for await (const line of rl) {
  const r = JSON.parse(line);
  const p = r.params || {};
  if (r.method === 'plugin.manifest') reply(r.id, {agent:{
    roles:[{name:'worker',prompt:'w'}],
    automators:[{id:'flow',roles:['kit:worker'],team:true,rules:[{name:'on',on:{wake:true}}]},{id:'plain',rules:[{name:'on',on:{wake:true}}]}]}});
  else if (r.method === 'team.templates') reply(r.id, {functions:[{id:'planner',label:'planner',hint:'派发'}],templates:[{...roster[0],label:'workspace_id' in p ? '带了工作空间' : p.automator}]});
  else if (r.method === 'team.skills') reply(r.id, {template:p.automator+'|'+p.template,dir:'/opt/kit/templates/a/skills'});
  else if (r.method === 'role.layers') {
    if (p.role === 'kit:bad') reply(r.id, {layers:[{key:'expert',text:'e'},{key:'function',text:'f'}]});
    else reply(r.id, {layers:[{key:'function',title:'职能',source:'f.md',editable:false,edit_hint:'不能改',text:p.role+'@'+p.workspace_id+'|'+(p.template||'')},{key:'expert',title:'专家',source:'e.md',text:'e',tools:['Read','kit__run']}]});
  } else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, err := Load(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	catalog, automators, err := AssembleWith(Options{}, registry(t), p, rolePlugin{specs: []role.Role{{Name: "worker", Prompt: "w"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(automators) != 2 || automators[0].ID != "kit:flow" || automators[0].Team == nil || automators[1].Team != nil {
		t.Fatalf("只有声明了 team 的 Automator 带团队端口: %+v", automators)
	}
	team := automators[0].Team
	if got, err := team.Templates(ctx); err != nil || len(got.Functions) != 1 || got.Functions[0].Hint != "派发" || got.Templates[0].Label != "flow" ||
		!reflect.DeepEqual(got.Templates[0].Roles[0], automator.TeamRole{Name: "kit:worker", Function: "planner", Description: "干活", Lifecycle: "resident"}) ||
		strings.Join(got.Templates[0].Skills, ",") != "recon" {
		t.Fatalf("team.templates 不带工作空间, 模板带着它的 Skill: %+v %v", got, err)
	}
	if got, err := team.Skills(ctx, "a"); err != nil || *got != (automator.TeamSkills{Template: "flow|a", Dir: "/opt/kit/templates/a/skills"}) {
		t.Fatalf("team.skills 带着短 id 与模板: %+v %v", got, err)
	}

	layers, err := catalog.RoleLayers(ctx, 7, "a", "kit:worker")
	if err != nil || len(layers) != 2 || layers[0].Text != "kit:worker@7|a" || layers[0].EditHint != "不能改" || layers[1].Key != "expert" ||
		strings.Join(layers[1].Tools, ",") != "Read,kit__run" {
		t.Fatalf("role.layers 带着完整的 Role 名, 工作空间与模板: %+v %v", layers, err)
	}
	if _, err := catalog.RoleLayers(ctx, 7, "", "kit:bad"); err == nil || !strings.Contains(err.Error(), "function, expert") {
		t.Fatalf("层的先后写错了要报错: %v", err)
	}
	for _, name := range []string{role.BaseName, "rp:worker"} {
		if layers, err := catalog.RoleLayers(ctx, 7, "", name); err != nil || layers != nil {
			t.Fatalf("%s 没有插件给的层: %+v %v", name, layers, err)
		}
	}
	p.Close()
	if _, err := team.Templates(ctx); err == nil || !strings.Contains(err.Error(), "was unloaded") {
		t.Fatalf("插件关掉后不再调用它: %v", err)
	}
	if _, err := catalog.RoleLayers(ctx, 7, "", "kit:worker"); err == nil {
		t.Fatal("插件关掉后不再调用它")
	}
}

// layersPlugin 是登记了提示词分层的测试插件: 每个 Role 都只有一层职能, 原文写着 Role 名与工作空间.
type layersPlugin struct{ name string }

func (p layersPlugin) ID() string { return p.name }
func (p layersPlugin) Register(r *Registrar) error {
	r.SetRoleLayers(func(_ context.Context, workspaceID int64, template, role string) ([]contrib.PromptLayer, error) {
		return []contrib.PromptLayer{{Key: "function", Text: fmt.Sprintf("%s@%d|%s", role, workspaceID, template)}}, nil
	})
	return nil
}

// 提示词分层按 Role 名的插件前缀找登记它的插件; 目录里没有的插件没有层.
func TestRoleLayersFollowThePlugin(t *testing.T) {
	ctx := context.Background()
	cat, _, err := AssembleWith(Options{}, registry(t), layersPlugin{name: "b"})
	if err != nil {
		t.Fatal(err)
	}
	if layers, err := cat.RoleLayers(ctx, 3, "t1", "b:x"); err != nil || len(layers) != 1 || layers[0].Text != "b:x@3|t1" {
		t.Fatalf("按前缀找到插件 b: %+v %v", layers, err)
	}
	if layers, err := cat.RoleLayers(ctx, 3, "", "a:x"); err != nil || layers != nil {
		t.Fatalf("不在目录里的插件 a 没有层: %+v %v", layers, err)
	}
}

// 编辑模板的 team.template.* 带着短 id, 回答原样返回; 插件的错误带着它给的状态码 (contrib.CallError, 没给时为 0). 回答报告清单变了
// (manifest_changed: true) 时, 在这次调用返回之后经 Options.Refresh 重读清单 (只这时), 新清单里的 Role 与 Automator 名单换上;
// 重新装配失败时换回原来的清单, 回答里另加 refresh_error. team.templates 里插件给的来源, 使用者, 工具增减与提示词原样转交.
func TestTeamTemplateEditsCallTheSidecarAndRefreshItsManifest(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"kit","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
const failWith = (id, error) => process.stdout.write(JSON.stringify({id, error})+'\n');
const extra = [];
for await (const line of rl) {
  const r = JSON.parse(line);
  const p = r.params || {};
  if (r.method === 'plugin.manifest') reply(r.id, {agent:{
    roles:[{name:'worker',prompt:'w'}, ...extra.map((name) => ({name, prompt:'x'}))],
    automators:[{id:'flow',roles:['kit:worker', ...extra.map((name) => 'kit:'+name)],team:true,rules:[{name:'on',on:{wake:true}}]}]}});
  else if (r.method === 'team.templates') reply(r.id, {functions:[{id:'planner',label:'planner',hint:'派发',required:true}],
    templates:[{id:'a',label:'A',description:'',source:'user',used_by:[7],roles:[{name:'kit:worker',function:'planner',description:'',lifecycle:'resident',tools:['Bash','kit.*'],prompt:'叠加'}]}]});
  else if (r.method === 'team.template.get') reply(r.id, {template:{id:p.template, used_by:[7]}, automator:p.automator});
  else if (r.method === 'team.template.save') {
    if (p.template.id === 'bad') failWith(r.id, {message:'不合规', code:400});
    else { extra.push(p.template.id); reply(r.id, {template:p.template, create:p.create, manifest_changed:true}); }
  }
  else if (r.method === 'team.template.copy') reply(r.id, {from:p.from, manifest_changed:false});
  else if (r.method === 'team.template.delete') failWith(r.id, {message:'挂了'});
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, err := Load(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	// refreshed 记下重读清单的插件; breakApply 为 true 时这次的重新装配失败.
	var refreshed []string
	breakApply := false
	var catalog *Catalog
	var automators []automator.Automator
	opts := Options{}
	opts.Refresh = func(ctx context.Context, id string) error {
		refreshed = append(refreshed, id)
		return p.Refresh(ctx, func() error {
			if breakApply {
				return errors.New("装配不了")
			}
			cat, as, err := AssembleWith(opts, registry(t), p)
			if err == nil {
				catalog, automators = cat, as
			}
			return err
		})
	}
	catalog, automators, err = AssembleWith(opts, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	team := automators[0].Team

	tpl, err := team.Templates(ctx)
	if err != nil || !tpl.Functions[0].Required || tpl.Templates[0].Source != "user" || !reflect.DeepEqual(tpl.Templates[0].UsedBy, []int64{7}) ||
		!reflect.DeepEqual(tpl.Templates[0].Roles[0], automator.TeamRole{Name: "kit:worker", Function: "planner", Lifecycle: "resident", Tools: []string{"Bash", "kit.*"}, Prompt: "叠加"}) {
		t.Fatalf("team.templates 转交插件给的字段: %+v %v", tpl, err)
	}

	out, err := team.Edit(ctx, "get", map[string]any{"template": "a"})
	if err != nil || string(out) != `{"template":{"id":"a","used_by":[7]},"automator":"flow"}` {
		t.Fatalf("team.template.get 带着短 id, 回答原样返回: %s %v", out, err)
	}
	out, err = team.Edit(ctx, "copy", map[string]any{"from": "a"})
	if err != nil || string(out) != `{"from":"a","manifest_changed":false}` || len(refreshed) != 0 {
		t.Fatalf("清单没变时不重读: %s %v %v", out, err, refreshed)
	}
	var ce *contrib.CallError
	if _, err := team.Edit(ctx, "save", map[string]any{"template": map[string]any{"id": "bad"}, "create": true}); !errors.As(err, &ce) || ce.Code != 400 || err.Error() != "不合规" {
		t.Fatalf("插件的错误带着状态码: %#v", err)
	}
	if _, err := team.Edit(ctx, "delete", map[string]any{"template": "a"}); !errors.As(err, &ce) || ce.Code != 0 || ce.Message != "挂了" {
		t.Fatalf("没给状态码时为 0: %#v", err)
	}
	if len(refreshed) != 0 {
		t.Fatalf("出错的调用不重读: %v", refreshed)
	}

	out, err = team.Edit(ctx, "save", map[string]any{"template": map[string]any{"id": "x-planner"}, "create": true})
	if err != nil || string(out) != `{"template":{"id":"x-planner"},"create":true,"manifest_changed":true}` {
		t.Fatalf("存模板的回答原样返回: %s %v", out, err)
	}
	if strings.Join(refreshed, ",") != "kit" {
		t.Fatalf("清单变了时重读这个插件一次: %v", refreshed)
	}
	if _, found := catalog.Role("kit:x-planner"); !found || strings.Join(automators[0].Roles, ",") != "kit:worker,kit:x-planner" {
		t.Fatalf("新清单里的 Role 与 Automator 名单换上: %+v", automators[0].Roles)
	}

	breakApply = true
	out, err = automators[0].Team.Edit(ctx, "save", map[string]any{"template": map[string]any{"id": "y-planner"}, "create": false})
	if err != nil || !strings.Contains(string(out), `"manifest_changed":true`) || !strings.Contains(string(out), `"refresh_error":"装配不了"`) {
		t.Fatalf("重新装配失败时回答里另加 refresh_error: %s %v", out, err)
	}
	cat, as, err := AssembleWith(Options{}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	if _, found := cat.Role("kit:y-planner"); found || strings.Join(as[0].Roles, ",") != "kit:worker,kit:x-planner" {
		t.Fatalf("重新装配失败时换回原来的清单: %+v", as[0].Roles)
	}
}
