package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"
	"github.com/ccobcode/ocellus/runtime/internal/locale"
)

// 清单里的名字可以写一个字符串 (两种语言都用它), 也可以写 {"en", "zh-CN"} 两种各一份; 写成对象时两种都要写, 别的语言不认.
func TestTextReadsAStringOrBothLanguages(t *testing.T) {
	var plain, both contrib.Text
	if err := json.Unmarshal([]byte(`"Graph"`), &plain); err != nil || plain.Object || plain.In(locale.En) != "Graph" || plain.In(locale.ZhCN) != "Graph" {
		t.Fatalf("字符串两种语言都用它: %+v %v", plain, err)
	}
	if err := json.Unmarshal([]byte(`{"en":"Findings","zh-CN":"发现"}`), &both); err != nil || !both.Object {
		t.Fatalf("对象形式: %+v %v", both, err)
	}
	if both.In(locale.En) != "Findings" || both.In(locale.ZhCN) != "发现" || both.Default() != "发现" || both.In("") != "发现" {
		t.Fatalf("按语言取, 没有请求语言时取简体中文: %+v", both)
	}
	for _, bad := range []string{`{"en":"Findings"}`, `{"zh-CN":"发现"}`, `{"en":"a","zh-CN":"b","fr":"c"}`, `{"en":"","zh-CN":"发现"}`, `12`} {
		var x contrib.Text
		if err := json.Unmarshal([]byte(bad), &x); err == nil {
			t.Errorf("%s 应被拒绝", bad)
		}
	}
	// 清单的签名 (比较清单变没变) 里两种写法各自原样: 字符串还是字符串, 对象还是对象
	if raw, _ := json.Marshal(plain); string(raw) != `"Graph"` {
		t.Fatalf("字符串编回字符串: %s", raw)
	}
	if raw, _ := json.Marshal(both); string(raw) != `{"en":"Findings","zh-CN":"发现"}` {
		t.Fatalf("对象编回对象: %s", raw)
	}
	var zero contrib.Text
	if err := json.Unmarshal([]byte(`null`), &zero); err != nil || !zero.IsZero() {
		t.Fatalf("null 是没写: %+v %v", zero, err)
	}
}

// 请求的界面语言只认宿主入口写好的头里的两种值; 记进 ctx 的也只有这两种.
func TestRequestLocaleOnlyTrustsTheTwoLocales(t *testing.T) {
	for value, want := range map[string]string{"en": locale.En, "zh-CN": locale.ZhCN, "": "", "fr": "", "zh": ""} {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if value != "" {
			r.Header.Set(locale.Header, value)
		}
		if got := contrib.RequestLocale(r); got != want {
			t.Errorf("头 %q -> %q, 想要 %q", value, got, want)
		}
	}
	ctx := context.Background()
	if contrib.LocaleOf(ctx) != "" || contrib.LocaleOf(contrib.WithLocale(ctx, "fr")) != "" || contrib.LocaleOf(contrib.WithLocale(ctx, locale.En)) != locale.En {
		t.Fatal("ctx 里只记两种语言之一")
	}
}

const namesPlugin = `
import readline from 'node:readline';
const rl = readline.createInterface({input:process.stdin});
const reply = (id, result) => process.stdout.write(JSON.stringify({id, result})+'\n');
for await (const line of rl) {
  const r = JSON.parse(line);
  const p = r.params || {};
  if (r.method === 'plugin.manifest') reply(r.id, {
    agent:{
      roles:[{name:'writer',displayName:{en:'Writer','zh-CN':'写手'},description:'d',prompt:'p'}],
      automators:[{id:'flow',name:{en:'Flow','zh-CN':'流转'},description:{en:'Moves work forward','zh-CN':'推进工作'},rules:[]}],
      mentions:[{kind:'note',label:{en:'Note','zh-CN':'笔记'},view:'detail'}],
    },
    window:{
      routes:[{name:'echo',method:'GET',path:'workspaces/{id}/echo'}],
      panes:[{key:'graph',label:'Graph'},{key:'findings',label:{en:'Findings','zh-CN':'发现'}}],
      views:[{key:'detail',label:{en:'Node','zh-CN':'节点详情'}},
             {key:'submit',label:{en:'Add information','zh-CN':'提交信息'},modal:true}],
    },
  });
  else if (r.method === 'mention.search') reply(r.id, {items:[{key:'k',label:String(p.locale)}]});
  else if (r.method === 'mention.resolve') reply(r.id, {entries:Object.fromEntries(p.keys.map((k) => [k, {label:String(p.locale),content:'c'}]))});
  else if (r.method === 'http.handle') reply(r.id, {status:200,body:{locale:p.locale ?? null}});
  else if (r.method === 'plugin.shutdown') { reply(r.id, null); process.exit(0); }
}
`

func namesPluginDir(t *testing.T, protocol int) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "plugin.json"), []byte(fmt.Sprintf(`{"id":"kit","entry":"index.js","protocol":%d}`, protocol)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "index.js"), []byte(namesPlugin), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 宿主只认协议 Protocol: 声明别的版本的插件不启动就加载失败, 报错写明两边的版本.
func TestOnlyTheHostProtocolLoads(t *testing.T) {
	if _, err := Load(context.Background(), namesPluginDir(t, Protocol-1), nil); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("only speaks protocol %d", Protocol)) {
		t.Fatalf("旧协议的插件应被拒绝: %v", err)
	}
}

// 清单的名字进目录后两种语言都在: 按界面语言取 (Text.In), 没有请求语言时是简体中文; Role 的显示名与 Automator 的名字, 说明经目录按语言取.
// 回答里有给人看的文字的调用带 locale (ctx 里有才带), 路由的调用带请求头里的语言.
func TestNamesFollowTheLocale(t *testing.T) {
	ctx := context.Background()
	p, err := Load(ctx, namesPluginDir(t, Protocol), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	cat, automators, err := AssembleWith(Options{Host: &recordingHost{}}, registry(t), p)
	if err != nil {
		t.Fatal(err)
	}
	labels := func(locale string) string {
		var out []string
		for _, pn := range cat.Panes() {
			out = append(out, pn.Label.In(locale))
		}
		for _, v := range cat.Views() {
			out = append(out, v.Label.In(locale))
		}
		for _, m := range cat.Mentions() {
			out = append(out, m.Label.In(locale))
		}
		return strings.Join(out, ", ")
	}
	if got, want := labels(locale.En), "Graph, Findings, Node, Add information, Note"; got != want {
		t.Fatalf("英文 = %s\n想要 %s", got, want)
	}
	zh := "Graph, 发现, 节点详情, 提交信息, 笔记"
	if got := labels(locale.ZhCN); got != zh {
		t.Fatalf("简体中文 = %s\n想要 %s", got, zh)
	}
	if got := labels(""); got != zh {
		t.Fatalf("没有请求语言时同简体中文: %s", got)
	}
	if name, ok := cat.RoleDisplayName("kit:writer", locale.En); !ok || name != "Writer" {
		t.Fatalf("Role 的英文显示名 = %q %v", name, ok)
	}
	if r, _ := cat.Role("kit:writer"); r == nil || r.DisplayName != "写手" {
		t.Fatalf("Role 上记的是简体中文那一份: %+v", r)
	}
	if name, desc, ok := cat.AutomatorText("kit:flow", locale.En); !ok || name != "Flow" || desc != "Moves work forward" {
		t.Fatalf("Automator 的英文名字与说明 = %q %q %v", name, desc, ok)
	}
	if len(automators) != 1 || automators[0].Name != "流转" || automators[0].Description != "推进工作" {
		t.Fatalf("Automator 上记的是简体中文那一份: %+v", automators)
	}
	if _, _, ok := cat.AutomatorText("kit:nope", locale.En); ok {
		t.Fatal("没声明的 Automator 没有名字")
	}

	k, _ := cat.Mention("kit/note")
	if items, err := k.Search(ctx, 1, "", 5); err != nil || items[0].Label != "undefined" {
		t.Fatalf("ctx 里没有语言时调用不带 locale: %+v %v", items, err)
	}
	en := contrib.WithLocale(ctx, locale.En)
	if items, err := k.Search(en, 1, "", 5); err != nil || items[0].Label != locale.En {
		t.Fatalf("mention.search 带 locale: %+v %v", items, err)
	}
	if es, err := k.Resolve(en, 1, []string{"k"}); err != nil || es["k"] == nil || es["k"].Label != locale.En {
		t.Fatalf("mention.resolve 带 locale: %+v %v", es, err)
	}
	for header, want := range map[string]string{"": `{"locale":null}`, locale.En: `{"locale":"en"}`, "fr": `{"locale":null}`} {
		req := httptest.NewRequest(http.MethodGet, "/plugins/kit/workspaces/3/echo", nil)
		if header != "" {
			req.Header.Set(locale.Header, header)
		}
		rec := httptest.NewRecorder()
		cat.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("头 %q: http.handle 的 locale = %d %s, 想要 %s", header, rec.Code, rec.Body.String(), want)
		}
	}
}
