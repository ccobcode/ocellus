package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/contrib"

	"github.com/ccobcode/ocellus/runtime/internal/locale"
	"github.com/ccobcode/ocellus/runtime/internal/plugin"
)

// noteKind 是一种引用 "note" (点开视图 detail, 文字里的 n<数字> 认作它的键): 检索按工作空间, 查询与条数给出键 (外加两条写不进
// 引用原文的); 读取只认得 "n1".
var noteKind = contrib.MentionKind{
	Plugin: "kit", Kind: "kit/note", Label: contrib.TextOf("笔记"), View: "detail", Pattern: "^n[0-9]+$",
	Search: func(_ context.Context, workspaceID int64, query string, limit int) ([]contrib.MentionItem, error) {
		return []contrib.MentionItem{
			{Key: fmt.Sprintf("p%d-%s-%d", workspaceID, query, limit), Label: "一条"},
			{Key: "bad{key}", Label: "花括号"},
			{Key: " ", Label: "空键"},
		}, nil
	},
	Resolve: func(_ context.Context, _ int64, keys []string) (map[string]*contrib.MentionEntry, error) {
		if slices.Contains(keys, "broken") {
			return nil, errors.New("库坏了")
		}
		out := map[string]*contrib.MentionEntry{}
		if slices.Contains(keys, "n1") {
			out["n1"] = &contrib.MentionEntry{MentionItem: contrib.MentionItem{Label: "笔记一"}, Meta: map[string]string{"state": "open"}, Content: "只给模型"}
		}
		return out, nil
	},
}

// 控制台的插件引用接口: 种类列表; 标签索引 (工作空间作用域, 写不进引用原文的键不列, 条数有上限). 没登记的种类, 不存在的工作空间
// 都是 404 (按键读条目见 refs_test.go).
func TestPluginMentionEndpoints(t *testing.T) {
	h := newHandler(t, Deps{Catalog: stubCatalog{Catalog: emptyCatalog(t), mentions: []contrib.MentionKind{noteKind}}, LookupWorkspace: workspaces(3)})

	var kinds struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(do(h, "GET", "/mention-kinds", "").Body.Bytes(), &kinds); err != nil {
		t.Fatal(err)
	}
	if len(kinds.Data) != 1 || kinds.Data[0]["kind"] != "kit/note" || kinds.Data[0]["plugin"] != "kit" || kinds.Data[0]["label"] != "笔记" ||
		kinds.Data[0]["view"] != "detail" || kinds.Data[0]["pattern"] != "^n[0-9]+$" || len(kinds.Data[0]) != 5 {
		t.Fatalf("种类列表只有完整名, 插件, 名字, 点开的视图与原样的 pattern: %+v", kinds.Data)
	}

	var items struct {
		Data []contrib.MentionItem `json:"data"`
	}
	if w := do(h, "GET", "/workspaces/3/mentions?kind=kit/note&limit=51", ""); w.Code != http.StatusBadRequest {
		t.Fatalf("limit 超过上限 400: %d %s", w.Code, w.Body)
	}
	w := do(h, "GET", fmt.Sprintf("/workspaces/3/mentions?kind=kit/note&q=+sql+&limit=%d", maxMentionLimit), "")
	if err := json.Unmarshal(w.Body.Bytes(), &items); err != nil || w.Code != http.StatusOK {
		t.Fatalf("检索 = %d %s", w.Code, w.Body.String())
	}
	if len(items.Data) != 1 || items.Data[0].Key != fmt.Sprintf("p3-sql-%d", maxMentionLimit) {
		t.Fatalf("查询去掉首尾空白, 条数封顶, 写不进引用的键不列: %+v", items.Data)
	}

	for path, want := range map[string]int{
		"/workspaces/3/mentions?kind=kit/nope":          http.StatusNotFound,
		"/workspaces/4/mentions?kind=kit/note":          http.StatusNotFound,
		"/workspaces/3/mentions?kind=kit/note&limit=-1": http.StatusBadRequest,
	} {
		if w := do(h, "GET", path, ""); w.Code != want {
			t.Errorf("%s = %d %s, want %d", path, w.Code, w.Body.String(), want)
		}
	}
}

// localePlugin 登记一种名字按语言各写一份的引用; 检索把调用带来的界面语言写在条目的名字上.
type localePlugin struct{}

func (localePlugin) ID() string { return "kit" }
func (localePlugin) Register(r *plugin.Registrar) error {
	r.AddMention(contrib.MentionKind{
		Kind: "note", Label: contrib.Text{En: "Note", Zh: "笔记", Object: true},
		Search: func(ctx context.Context, _ int64, _ string, _ int) ([]contrib.MentionItem, error) {
			return []contrib.MentionItem{{Key: "k", Label: "locale=" + contrib.LocaleOf(ctx)}}, nil
		},
		Resolve: func(context.Context, int64, []string) (map[string]*contrib.MentionEntry, error) {
			return nil, errors.New("没有")
		},
	})
	return nil
}

// 列表接口按请求头里的界面语言 (宿主入口写好的) 挑名字, 回的仍是字符串; 没有这个头时是简体中文那一份.
// 经 Handler() 进来的请求把界面语言记进 ctx, 插件的调用带着它.
func TestPluginNamesFollowTheRequestLocale(t *testing.T) {
	cat, _, err := plugin.AssembleWith(plugin.Options{}, builtinRegistry(t), localePlugin{})
	if err != nil {
		t.Fatal(err)
	}
	h := newHandler(t, Deps{Catalog: cat, LookupWorkspace: workspaces(3)})
	get := func(path, lang string) string {
		req := httptest.NewRequest("GET", path, nil)
		if lang != "" {
			req.Header.Set(locale.Header, lang)
		}
		w := httptest.NewRecorder()
		h.Handler().ServeHTTP(w, req)
		return w.Body.String()
	}
	for locale, want := range map[string]string{"en": `"label":"Note"`, "zh-CN": `"label":"笔记"`, "": `"label":"笔记"`, "fr": `"label":"笔记"`} {
		if body := get("/mention-kinds", locale); !strings.Contains(body, want) || strings.Contains(body, `"en"`) {
			t.Errorf("语言 %q 的种类列表 = %s, 想要含 %s", locale, body, want)
		}
	}
	if body := get("/workspaces/3/mentions?kind=kit/note", "en"); !strings.Contains(body, `"label":"locale=en"`) {
		t.Fatalf("插件的调用应带着请求的界面语言: %s", body)
	}
	if body := get("/workspaces/3/mentions?kind=kit/note", ""); !strings.Contains(body, `"label":"locale="`) {
		t.Fatalf("没有界面语言时调用不带: %s", body)
	}
}
