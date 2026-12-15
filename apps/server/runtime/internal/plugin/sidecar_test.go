package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
)

func TestPluginRegistersToolRoleAutomatorAndLifecycle(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"demo","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') {
    process.stdout.write(JSON.stringify({id:r.id,result:{
      agent:{
        prompt:'项目数据说明',
        tools:[{name:'echo',description:'echo',readOnly:true,schema:{type:'object'}}],
        roles:[{name:'worker',displayName:'assignee',icon:'telescope',description:'demo',prompt:'demo',tools:['Read','demo__echo']}],
        automators:[{id:'auto',name:'演示',description:'唤醒后什么也不做',roles:['demo:worker'],rules:[{name:'start',on:{wake:true}}]}]
      },
      window:{
        routes:[{name:'ping',method:'GET',path:'ping'}],
        views:[{key:'detail',label:'Detail',sharedTab:true}]
      }
    }})+'\n');
  } else if (r.method === 'tool.call') {
    process.stdout.write(JSON.stringify({id:r.id,result:{output:'ok'}})+'\n');
  } else if (r.method === 'automator.invoke') {
    process.stdout.write(JSON.stringify({id:r.id,result:null})+'\n');
  } else if (r.method === 'http.handle') {
    process.stdout.write(JSON.stringify({id:r.id,result:{status:200,body:{ok:true}}})+'\n');
  } else if (r.method === 'plugin.shutdown') {
    process.stdout.write(JSON.stringify({id:r.id,result:null})+'\n');
    process.exit(0);
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	reg := registry(t)
	catalog, automators, err := AssembleWith(Options{Host: &recordingHost{}}, reg, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(automators) != 1 || automators[0].ID != "demo:auto" || automators[0].Description != "唤醒后什么也不做" || fmt.Sprint(automators[0].Roles) != "[demo:worker]" {
		t.Fatalf("automators = %+v", automators)
	}
	if got := catalog.PluginPrompts(); len(got) != 1 || got[0].Plugin != "demo" || got[0].Text != "项目数据说明" {
		t.Fatalf("公共说明应进入目录: %+v", got)
	}
	worker, ok := catalog.Role("demo:worker")
	if ok && worker.DisplayName != "assignee" {
		t.Fatalf("清单里的 displayName 应成为 Role 的显示名, 得到 %q", worker.DisplayName)
	}
	if ok && worker.Icon != "telescope" {
		t.Fatalf("清单里的 icon 应原样成为 Role 的图标, 得到 %q", worker.Icon)
	}
	if !ok {
		t.Fatalf("manifest 的 Role 应进入目录: %+v", worker)
	}
	if fmt.Sprint(worker.Tools) != "[Read demo__echo]" {
		t.Fatalf("manifest tools 应原样进入 Role: %v", worker.Tools)
	}
	def, ok := reg.Get("demo__echo")
	if !ok {
		t.Fatal("demo__echo not registered")
	}
	result := def.Call(context.Background(), nil, json.RawMessage(`{}`))
	if result.Output != "ok" || result.IsError {
		t.Fatalf("result = %+v", result)
	}
	if views := catalog.Views(); len(views) != 1 || views[0].Key != "detail" || !views[0].SharedTab {
		t.Fatalf("manifest views (sharedTab) 应进 Catalog: %+v", views)
	}
	mux := http.NewServeMux()
	mux.Handle("/", catalog)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/plugins/demo/ping", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("命名空间路由 /plugins/demo/ping = %d %s", rec.Code, rec.Body.String())
	}
	p.Close()
	result = def.Call(context.Background(), nil, json.RawMessage(`{}`))
	if !result.IsError {
		t.Fatal("disabled plugin must not execute tools")
	}
}

// 清单里的引用种类进目录 (完整名带插件名): 检索与按键读取走 mention.search / mention.resolve, 带着短名, 查询, 条数与工作空间;
// 按键读是一次读一组 (读不到的键不在结果里); 字符串内容原样附给模型, 对象留作 JSON, meta 原样; 插件报的错原样返回; 插件关掉后不再调用它.
func TestPluginMentionsCallTheSidecar(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"kit","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  const p = r.params || {};
  if (r.method === 'plugin.manifest') reply(r.id, {window:{views:[{key:'detail',label:'详情'}]},agent:{mentions:[{kind:'note',label:'笔记',view:'detail',pattern:'^n[0-9]+$'}]}});
  else if (r.method === 'mention.search') reply(r.id, {items:[{key:[p.kind,p.query,p.limit,p.workspace_id].join('|'),label:'一条',hint:'补充'}]});
  else if (r.method === 'mention.resolve') {
    if (p.keys.includes('broken')) { process.stdout.write(JSON.stringify({id:r.id,error:{message:'库坏了'}})+'\n'); continue; }
    const entries = {};
    for (const key of p.keys) {
      if (key === 'missing') continue;
      entries[key] = key === 'obj' ? {label:'对象',content:{a:1},meta:{severity:'high'}} : {label:'笔记 '+key,hint:'h',content:'# 正文 '+p.workspace_id};
    }
    entries.extra = {label:'没要的'};
    reply(r.id, {entries});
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
	catalog, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	k, ok := catalog.Mention("kit/note")
	if !ok || k.Label.Default() != "笔记" || k.Plugin != "kit" || k.View != "detail" || k.Pattern != "^n[0-9]+$" {
		t.Fatalf("清单里的引用种类应进目录 (pattern 原样): %+v", catalog.Mentions())
	}
	items, err := k.Search(ctx, 9, "abc", 4)
	if err != nil || len(items) != 1 || items[0].Key != "note|abc|4|9" || items[0].Hint != "补充" {
		t.Fatalf("mention.search 带着短名, 查询, 条数与工作空间: %+v %v", items, err)
	}
	es, err := k.Resolve(ctx, 9, []string{"n1", "obj", "missing"})
	if err != nil || len(es) != 2 {
		t.Fatalf("一次读一组, 读不到的与没要的键不在里面: %+v %v", es, err)
	}
	if e := es["n1"]; e.Key != "n1" || e.Label != "笔记 n1" || e.Content != "# 正文 9" || e.Meta != nil {
		t.Fatalf("字符串内容原样: %+v", e)
	}
	content, _ := es["obj"].Content.(json.RawMessage)
	meta, _ := es["obj"].Meta.(json.RawMessage)
	if string(content) != `{"a":1}` || string(meta) != `{"severity":"high"}` {
		t.Fatalf("对象内容留作 JSON, meta 原样: %+v", es["obj"])
	}
	if _, err := k.Resolve(ctx, 9, []string{"broken"}); err == nil || !strings.Contains(err.Error(), "库坏了") {
		t.Fatalf("插件报的错原样返回: %v", err)
	}
	p.Close()
	if _, err := k.Search(ctx, 9, "abc", 4); err == nil {
		t.Fatal("插件关掉后不再调用它")
	}
}

// 插件路由声明里的每个路径参数 ({名字} 段) 都经 http.handle 的 path_values 交给插件, 不只工作空间的 id.
func TestRouteParamsAllReachThePlugin(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"demo","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, {window:{routes:[{name:'items',method:'GET',path:'workspaces/{id}/goals/{host_goal_id}/items'}]}});
  else if (r.method === 'http.handle') reply(r.id, {status:200, body:{route:r.params.route, path_values:r.params.path_values}});
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	cat.ServeHTTP(rec, httptest.NewRequest("GET", "/plugins/demo/workspaces/7/goals/12/items", nil))
	var got struct {
		Route      string            `json:"route"`
		PathValues map[string]string `json:"path_values"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK {
		t.Fatalf("%d %s: %v", rec.Code, rec.Body.String(), err)
	}
	if got.Route != "items" || fmt.Sprint(got.PathValues) != "map[host_goal_id:12 id:7]" {
		t.Fatalf("路由的两个参数都要到插件: %+v", got)
	}
}

// 插件回了 HTTP 不认的状态码时插件路由回 502 (plugin.badStatus) 而不是让宿主 panic; 请求体不是 JSON 时回 400, 不交给插件.
func TestPluginRoutesRefuseBadStatusAndNonJSONBodies(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"demo","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, {window:{routes:[{name:'odd',method:'POST',path:'odd'}]}});
  else if (r.method === 'http.handle') reply(r.id, {status:42, body:{}});
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	cat.ServeHTTP(rec, httptest.NewRequest("POST", "/plugins/demo/odd", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), `"key":"plugin.badStatus"`) {
		t.Fatalf("状态码 42: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	cat.ServeHTTP(rec, httptest.NewRequest("POST", "/plugins/demo/odd", strings.NewReader(`not json`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), `"key":"request.badBody"`) {
		t.Fatalf("非 JSON 请求体: %d %s", rec.Code, rec.Body.String())
	}
}

// 插件那边没能回答 (调用超时, 中途退出, 已经不在运行) 时, 插件路由一律回 502 与 key plugin.noAnswer, 控制台按它显示.
func TestPluginRoutesAnswer502WhenThePluginCannotAnswer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"demo","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, {window:{routes:[{name:'slow',method:'GET',path:'slow'},{name:'crash',method:'GET',path:'crash'}]}});
  else if (r.method === 'http.handle' && r.params.route === 'slow') setTimeout(() => reply(r.id, {status:200, body:{}}), 300);
  else if (r.method === 'http.handle') process.exit(1);
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string, wait time.Duration) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), wait)
		defer cancel()
		rec := httptest.NewRecorder()
		cat.ServeHTTP(rec, httptest.NewRequest("GET", "/plugins/demo/"+path, nil).WithContext(ctx))
		var env struct {
			Key  string         `json:"key"`
			Args map[string]any `json:"args"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil || rec.Code != http.StatusBadGateway || env.Key != "plugin.noAnswer" || env.Args["plugin"] != "demo" {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body.String())
		}
	}
	get("slow", 50*time.Millisecond) // 超时
	time.Sleep(400 * time.Millisecond)
	get("crash", 5*time.Second) // 中途退出
	get("slow", 5*time.Second)  // 已经不在运行
}

// someWorkspaces 是只有给定工作空间的插件端口.
type someWorkspaces struct {
	contrib.Host
	ids []int64
}

func (h someWorkspaces) WorkspaceExists(_ context.Context, id int64) (bool, error) {
	return slices.Contains(h.ids, id), nil
}

// 工作空间只由紧跟 workspaces/ 的 {id} 派生: 别处名为 id 的路径参数加载失败; workspaces/{id} 指向不在的工作空间 (或不是数字) 时回 404,
// 不调插件.
func TestWorkspaceRoutesNameAnExistingWorkspace(t *testing.T) {
	ctx := context.Background()
	for _, path := range []string{"items/{id}", "{id}", "workspaces/x/{id}", "files/{id...}"} {
		if _, err := Load(ctx, writePlugin(t, "demo", `[{name:'r',path:'`+path+`'}]`), nil); err == nil || !strings.Contains(err.Error(), "can only follow workspaces/") {
			t.Errorf("路由 %s 应加载失败: %v", path, err)
		}
	}
	dir := writeUnit(t, t.TempDir(), "demo", `{window:{routes:[{name:'r',path:'workspaces/{id}/items/{item}'}]}}`)
	p, err := Load(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: someWorkspaces{ids: []int64{7}}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]int{
		"/plugins/demo/workspaces/7/items/3": http.StatusOK,
		"/plugins/demo/workspaces/8/items/3": http.StatusNotFound,
		"/plugins/demo/workspaces/x/items/3": http.StatusNotFound,
	} {
		rec := httptest.NewRecorder()
		cat.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != want {
			t.Errorf("%s: %d %s, want %d", path, rec.Code, rec.Body.String(), want)
		}
	}
}

// 工具的参数 schema 在加载时校验: 不是 object, 或写坏了的插件加载失败, 指出工具; 不写的照常.
func TestToolSchemasAreCheckedAtLoad(t *testing.T) {
	ctx := context.Background()
	for name, manifest := range map[string]string{
		"会话工具不是 object": `{agent:{tools:[{name:'t',schema:{type:'array'}}]}}`,
		"schema 写坏":     `{agent:{tools:[{name:'t',schema:{type:'object',properties:{a:{$ref:'#/nope'}}}}]}}`,
	} {
		if _, err := Load(ctx, writeManifest(t, "demo", Protocol, manifest), nil); err == nil || !strings.Contains(err.Error(), "parameter schema") {
			t.Errorf("%s: 应加载失败: %v", name, err)
		}
	}
	p, err := Load(ctx, writeManifest(t, "demo", Protocol, `{agent:{tools:[{name:'t'}]}}`), nil)
	if err != nil {
		t.Fatalf("不写 schema 与 object 的照常: %v", err)
	}
	p.Close()
}

// writePlugin 写一个插件目录: 清单里只有给定的 routes (JS 字面量).
func writePlugin(t *testing.T, id, routes string) string {
	return writeManifest(t, id, Protocol, `{window:{routes:`+routes+`}}`)
}

// writeManifest 写一个声明协议 protocol 的插件目录, 清单是 manifest (JS 字面量).
func writeManifest(t *testing.T, id string, protocol int, manifest string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(fmt.Sprintf(`{"id":"%s","entry":"index.js","protocol":%d}`, id, protocol)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') reply(r.id, `+manifest+`);
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 路由写坏 ({id 没闭合) 或同一插件的两条路由撞模式 (含不写方法当 GET 的) 时, http.ServeMux 注册会 panic.
// 加载时先试注册, 变成加载错误 (报错里没有宿主的源码位置); 启动与热重载走的都是这里, 不会等到装配目录时 panic 把宿主带崩.
func TestUnregistrableRoutesFailTheLoad(t *testing.T) {
	ctx := context.Background()
	for name, c := range map[string]struct{ routes, want string }{
		"路径写坏":      {`[{name:'g',path:'workspaces/{id/graph'}]`, "bad wildcard"},
		"两条路由撞模式":   {`[{name:'a',path:'items/{x}'},{name:'b',path:'items/{y}'}]`, "conflicts with"},
		"不写方法当 GET": {`[{name:'a',path:'items'},{name:'b',method:'GET',path:'items'}]`, "conflicts with"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := writePlugin(t, "demo", c.routes)
			_, err := Load(ctx, dir, nil)
			if err == nil || !strings.Contains(err.Error(), "cannot be mounted") || !strings.Contains(err.Error(), c.want) || strings.Contains(err.Error(), "registered at") {
				t.Fatalf("应是加载错误: %v", err)
			}
		})
	}
	p, err := Load(ctx, writePlugin(t, "demo", `[{name:'a',path:'items/{x}'},{name:'b',method:'POST',path:'items/{x}'},{name:'c',path:'items/{x}/more'}]`), nil)
	if err != nil {
		t.Fatalf("方法不同或多一段的路由不撞: %v", err)
	}
	p.Close()
}

// 宿主的插件管理接口与插件路由同在 /plugins/ 下: id 是 install, installed 的插件不启动就加载失败;
// 路由的第一段是 enable, disable, reload, assets 的插件拿到清单后加载失败 (子进程关掉), 报错指出名字与占用它的接口;
// 别的段里出现这些词不受限.
func TestReservedNamesFailTheLoad(t *testing.T) {
	ctx := context.Background()
	h := NewManager(ManagerConfig{})
	for _, id := range []string{"install", "installed"} {
		if _, err := h.load(ctx, writePlugin(t, id, `[]`)); err == nil || !strings.Contains(err.Error(), `"`+id+`"`) || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("id %s 应加载失败并指出名字: %v", id, err)
		}
	}
	for path, endpoint := range map[string]string{
		"enable":           "POST /plugins/demo/enable",
		"/disable":         "POST /plugins/demo/disable",
		"reload/{x}":       "POST /plugins/demo/reload",
		"assets/{file...}": "GET /plugins/demo/assets/",
	} {
		routes := `[{name:'r',method:'GET',path:'` + path + `'}]`
		if _, err := Load(ctx, writePlugin(t, "demo", routes), nil); err == nil || !strings.Contains(err.Error(), "reserved") || !strings.Contains(err.Error(), endpoint) {
			t.Errorf("路由 %s 应加载失败并指出占用它的 %s: %v", path, endpoint, err)
		}
	}
	p, err := Load(ctx, writePlugin(t, "demo", `[{name:'r',method:'POST',path:'workspaces/{id}/enable'},{name:'a',path:'workspaces/{id}/assets'},{name:'i',path:'installed'}]`), nil)
	if err != nil {
		t.Fatalf("别的段里的 enable, assets 与第一段的 installed 不受限: %v", err)
	}
	p.Close()
}

// 工具结果带 wake (本插件一个 Automator 的短 id): 工具调用返回之后宿主为调用所在的工作空间排唤醒 (开关关着由引擎忽略, 见
// automator 的 TestWakeQueuesAnEventForAnEnabledSwitchOnly); 不带就不排; 没有这个 Automator 只记日志, 工具结果照旧.
func TestToolResultWakeQueuesTheCallersWorkspace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(`{"id":"wk","entry":"index.js","protocol":8}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(`
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
for await (const line of rl) {
  const r = JSON.parse(line);
  if (r.method === 'plugin.manifest') {
    process.stdout.write(JSON.stringify({id:r.id,result:{agent:{
      tools:[{name:'nudge',description:'nudge',schema:{type:'object'}}],
      roles:[{name:'worker',description:'demo',prompt:'demo',tools:['wk__nudge']}],
      automators:[{id:'auto',name:'唤醒演示',description:'d',roles:['wk:worker'],rules:[{name:'w',on:{wake:true}}]}]
    }}})+'\n');
  } else if (r.method === 'tool.call') {
    const wake = r.params.input.wake;
    process.stdout.write(JSON.stringify({id:r.id,result:wake ? {output:'ok',wake} : {output:'ok'}})+'\n');
  } else if (r.method === 'plugin.shutdown') {
    process.stdout.write(JSON.stringify({id:r.id,result:null})+'\n');
    process.exit(0);
  }
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	host := &recordingHost{}
	reg := registry(t)
	opts := Options{Host: host}
	if _, _, err := AssembleWith(opts, reg, p); err != nil {
		t.Fatal(err)
	}
	def, ok := reg.Get("wk__nudge")
	if !ok {
		t.Fatal("wk__nudge not registered")
	}
	call := func(input string) tool.Result {
		return def.Call(context.Background(), capabilityEnv{workspaceID: 7}, json.RawMessage(input))
	}
	if r := call(`{"wake":"auto"}`); r.IsError || r.Output != "ok" || len(host.wakes) != 1 || host.wakes[0] != "wk:auto@7" {
		t.Fatalf("带 wake 的结果: %+v, 唤醒 %+v", r, host.wakes)
	}
	if r := call(`{}`); r.IsError || len(host.wakes) != 1 {
		t.Fatalf("不带 wake 不排: %+v, 唤醒 %+v", r, host.wakes)
	}
	if r := call(`{"wake":"nope"}`); r.IsError || r.Output != "ok" || len(host.wakes) != 1 {
		t.Fatalf("没有这个 Automator 只记日志, 结果照旧: %+v, 唤醒 %+v", r, host.wakes)
	}
}

// 清单按领域分组写 (agent, window): 分组里的路由与分区装进目录; 顶层写了别的键 (平铺的 routes 之类) 的加载失败, 报错指出那个键.
func TestManifestIsGroupedByDomain(t *testing.T) {
	ctx := context.Background()
	if _, err := Load(ctx, writeManifest(t, "demo", Protocol, `{routes:[{name:'g',path:'workspaces/{id}/graph'}]}`), nil); err == nil || !strings.Contains(err.Error(), `"routes"`) {
		t.Fatalf("顶层的平铺字段应被拒绝: %v", err)
	}
	p, err := Load(ctx, writeManifest(t, "demo", Protocol, `{agent:{roles:[]}, window:{routes:[{name:'g',path:'workspaces/{id}/graph'}], panes:[{key:'main',label:'Main'}]}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	if panes := cat.Panes(); len(panes) != 1 || panes[0].Key != "main" {
		t.Fatalf("分组里的分区: %+v", panes)
	}
	if _, pattern := cat.mux.Handler(httptest.NewRequest("GET", "/plugins/demo/workspaces/7/graph", nil)); pattern == "" {
		t.Fatal("分组里的路由没挂上")
	}
}

// writeSilentPlugin 写一个插件目录: 进程起来, 但从不回答任何调用.
func writeSilentPlugin(t *testing.T, id string) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"plugin.json": fmt.Sprintf(`{"id":"%s","entry":"index.js","protocol":%d}`, id, Protocol),
		"index.js":    "setInterval(() => {}, 1000);\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// 入口永远不回答清单的插件在 manifestWait 内加载失败, 子进程随即被杀掉, 不等收口.
func TestAPluginThatNeverAnswersTheManifestFailsToLoad(t *testing.T) {
	old := manifestWait
	manifestWait = 300 * time.Millisecond
	t.Cleanup(func() { manifestWait = old })
	begin := time.Now()
	_, err := Load(context.Background(), writeSilentPlugin(t, "mute"), nil)
	if err == nil || !strings.Contains(err.Error(), "did not answer with its manifest") {
		t.Fatalf("应报没有回答清单: %v", err)
	}
	if d := time.Since(begin); d > 2*time.Second {
		t.Fatalf("加载失败应在期限前后返回, 用了 %s", d)
	}
}

// Role 的 toolContracts 只许改本插件工具的说明: 指向别的插件的工具, 宿主工具 (Bash), 不在这个 Role 的工具集里的, 或参数路径不在 schema 里的
// 加载失败; 合成的 schema 只有写到的参数的说明变了 (数组先进 items), 没写参数时不换 schema.
func TestToolContractsRewriteOnlyOwnToolDescriptions(t *testing.T) {
	ctx := context.Background()
	const tools = `tools:[{name:'finish',description:'原说明',schema:{type:'object',properties:{summary:{type:'string',description:'原 summary'},
		items:{type:'array',items:{type:'object',properties:{claim:{type:'string',description:'原 claim'},quote:{type:'string'}}}}}}}]`
	role := func(refs, contracts string) string {
		return `{agent:{` + tools + `,roles:[{name:'w',tools:[` + refs + `],toolContracts:[` + contracts + `]}]}}`
	}
	for name, c := range map[string]struct{ manifest, want string }{
		"别的插件的工具": {role(`'other__finish'`, `{name:'other__finish',description:'x'}`), "is not a tool of this plugin"},
		"宿主工具":    {role(`'Bash'`, `{name:'Bash',description:'x'}`), "is not a tool of this plugin"},
		"不在工具集里":  {role(``, `{name:'demo__finish',description:'x'}`), "is not in this role's tool set"},
		"参数路径不在":  {role(`'demo__finish'`, `{name:'demo__finish',params:{'items.nope':'x'}}`), "no parameter items.nope"},
	} {
		if _, err := Load(ctx, writeManifest(t, "demo", Protocol, c.manifest), nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 应加载失败 (%s): %v", name, c.want, err)
		}
	}
	p, err := Load(ctx, writeManifest(t, "demo", Protocol, `{agent:{`+tools+`,roles:[
		{name:'w',tools:['demo__finish'],toolContracts:[{name:'demo__finish',description:'本团队的说明',params:{summary:'一句话','items.claim':'看到的事实'}}]},
		{name:'v',tools:['demo.*'],toolContracts:[{name:'demo__finish',description:'只改说明'}]}]}}`), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, _, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	w, _ := cat.Role("demo:w")
	if len(w.ToolContracts) != 1 || w.ToolContracts[0].Name != "demo__finish" || w.ToolContracts[0].Description != "本团队的说明" {
		t.Fatalf("重写: %+v", w.ToolContracts)
	}
	want := `{"properties":{"items":{"items":{"properties":{"claim":{"description":"看到的事实","type":"string"},"quote":{"type":"string"}},"type":"object"},"type":"array"},` +
		`"summary":{"description":"一句话","type":"string"}},"type":"object"}`
	if got := string(w.ToolContracts[0].Schema); got != want {
		t.Fatalf("合成的 schema = %s\n想要 %s", got, want)
	}
	if v, _ := cat.Role("demo:v"); len(v.ToolContracts) != 1 || v.ToolContracts[0].Schema != nil {
		t.Fatalf("没写参数时不换 schema: %+v", v.ToolContracts)
	}
}

// Automator 的规则与 hook 在加载清单时校验: 规则只能订生命周期事件 (同 Claude Code 的名字, 如 SubagentStart, Stop), 介入类事件与不认的名字,
// 以及不认的 hook 事件名加载失败.
func TestAutomatorSubscriptionsAreCheckedAtLoad(t *testing.T) {
	ctx := context.Background()
	automator := func(rules, hooks string) string {
		return `{agent:{automators:[{id:'a',rules:[` + rules + `],hooks:[` + hooks + `]}]}}`
	}
	for name, c := range map[string]struct{ manifest, want string }{
		"不认的生命周期事件":   {automator(`{name:'r',on:{hook:'ChildStart'}}`, ``), "a rule cannot subscribe to hook event"},
		"介入类事件不能订阅":   {automator(`{name:'r',on:{hook:'PreToolUse'}}`, ``), "a rule cannot subscribe to hook event"},
		"只有工具完成能限定工具": {automator(`{name:'r',on:{hook:'Stop',tools:['Bash']}}`, ``), "subscription can name tools"},
		"不认的 hook 事件": {automator(``, `{name:'h',event:'SessionEnd'}`), "unknown event"},
	} {
		if _, err := Load(ctx, writeManifest(t, "demo", Protocol, c.manifest), nil); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: 应加载失败 (%s): %v", name, c.want, err)
		}
	}
	p, err := Load(ctx, writeManifest(t, "demo", Protocol, automator(`{name:'s',on:{hook:'SubagentStart'}},{name:'b',on:{hook:'tool.completed',tools:['Bash']}}`,
		`{name:'h',event:'PreToolUse',matcher:'Bash'}`)), nil)
	if err != nil {
		t.Fatalf("Claude Code 的事件名照常: %v", err)
	}
	p.Close()
}
