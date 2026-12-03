package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/fstools"
	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// fakePluginMentions 按 "工作空间|种类:键" 给出插件条目的名字与内容; 不在表里的报读不到 (种类没有登记, 条目不存在, 别的工作空间的).
type fakePluginMentions map[string]struct {
	label   string
	content any
}

func (f fakePluginMentions) PluginMention(_ context.Context, workspaceID int64, kind, key string) (string, any, error) {
	if e, ok := f[fmt.Sprintf("%d|%s:%s", workspaceID, kind, key)]; ok {
		return e.label, e.content, nil
	}
	return "", nil, errors.New("读不到")
}

func (f fakePluginMentions) PluginMentionKinds() []PluginMentionKind { return nil }

// pluginKinds 只给出登记着的种类 (系统提示用).
type pluginKinds []PluginMentionKind

func (pluginKinds) PluginMention(context.Context, int64, string, string) (string, any, error) {
	return "", nil, errors.New("读不到")
}
func (k pluginKinds) PluginMentionKinds() []PluginMentionKind { return k }

// pluginForms 是 plugin-mentions 领域的基线 (没有插件登记引用, 或没接上插件能力时为空).
func pluginForms(h *Harness) string {
	d := pluginMentionsContext{h: h}
	now, ok := d.Now(context.Background(), &Occasion{})
	if !ok {
		return ""
	}
	c := d.Diff(nil, now)
	if len(c.Parts) == 0 {
		return ""
	}
	text, _ := reminderText(c.Parts[0].Text)
	return text
}

// 插件引用的写法 (领域 plugin-mentions) 按插件一行, 种类按登记的先后; 没有插件登记引用 (或没接上插件能力) 时什么也不说.
func TestPluginMentionPromptListsKindsPerPlugin(t *testing.T) {
	h := &Harness{plugins: pluginKinds{
		{Plugin: "kit", Kind: "kit/finding", Label: "发现"},
		{Plugin: "kit", Kind: "kit/fact", Label: "事实"},
		{Plugin: "net", Kind: "net/zone", Label: "区域"},
	}}
	got := pluginForms(h)
	// 短名全局唯一且不撞宿主自带种类时广告短名 (与插件在正文里用的裸名一致).
	if !strings.HasSuffix(got, "\n- kit: 发现 @{finding:key}, 事实 @{fact:key}\n- net: 区域 @{zone:key}") || !strings.Contains(got, "the key is the entry id") {
		t.Fatalf("插件引用的写法:\n%s", got)
	}
	for _, h := range []*Harness{{}, {plugins: pluginKinds{}}} {
		if got := pluginForms(h); got != "" {
			t.Fatalf("没有插件登记引用时什么也不说: %q", got)
		}
	}
}

// 短名在插件间冲突, 或撞上宿主自带种类时, 那一条退回全名, 其余仍用短名.
func TestPluginMentionPromptFallsBackToFullKind(t *testing.T) {
	h := &Harness{plugins: pluginKinds{
		{Plugin: "kit", Kind: "kit/fact", Label: "事实"},
		{Plugin: "net", Kind: "net/fact", Label: "事实"},
		{Plugin: "net", Kind: "net/zone", Label: "区域"},
		{Plugin: "box", Kind: "box/session", Label: "会话"},
		{Plugin: "box", Kind: "box/workspace", Label: "空间"},
	}}
	got := pluginForms(h)
	want := "\n- kit: 事实 @{kit/fact:key}\n- net: 事实 @{net/fact:key}, 区域 @{zone:key}\n- box: 会话 @{box/session:key}, 空间 @{box/workspace:key}"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("短名冲突或撞宿主自带种类应退回全名:\n%s", got)
	}
}

// 插件条目的引用: 按出现的先后每个附一次, 块上带名字; 插件给的文字原样, 对象编成 JSON; 只认会话所属工作空间的, 读不到的写进说明;
// 说明里给出出现过的种类的写法; 没接上插件能力时插件条目照原文交给模型.
func TestPluginMentionsAttachWithLabels(t *testing.T) {
	h := &Harness{plugins: fakePluginMentions{
		"38|kit/finding:f1": {label: "limit 默认值不符", content: "# 发现\n列表接口的 limit 默认值与文档不符"},
		"38|kit/fact:x":     {label: "默认 20", content: map[string]any{"limit": 20}},
		"7|kit/finding:f2":  {label: "别的工作空间", content: "不该附上"},
	}}
	parts := h.mentionParts(38, "看 @{kit/finding:f1} 与 @{kit/fact:x}, 再看 @{kit/finding:f1} 和 @{kit/finding:f2}")
	if len(parts) != 3 {
		t.Fatalf("两个条目块加一句说明: %+v", parts)
	}
	if want := "<ocellus-mention kind=\"kit/finding\" key=\"f1\" label=\"limit 默认值不符\"><![CDATA[# 发现\n列表接口的 limit 默认值与文档不符]]></ocellus-mention>"; parts[0].Text != want {
		t.Fatalf("文字原样, 块上带名字:\n%s\nwant\n%s", parts[0].Text, want)
	}
	if want := "<ocellus-mention kind=\"kit/fact\" key=\"x\" label=\"默认 20\"><![CDATA[{\"limit\":20}]]></ocellus-mention>"; parts[1].Text != want {
		t.Fatalf("对象编成 JSON:\n%s\nwant\n%s", parts[1].Text, want)
	}
	note := parts[2].Text
	if !strings.Contains(note, "plugin entries") || !strings.Contains(note, "@{kit/finding:key}, @{kit/fact:key}") ||
		!strings.Contains(note, "@{kit/finding:f2} (the plugin could not provide it") {
		t.Fatalf("说明: 以插件条目为准, 出现过的种类的写法, 没附上的: %s", note)
	}
	if got := (&Harness{}).mentionParts(38, "@{kit/finding:f1}"); got != nil {
		t.Fatalf("没接上插件能力时引用照原文交给模型: %+v", got)
	}
}

// 会话标题里的插件条目写名字 (键多是不可读的 id), 查不到的写键.
func TestTitlesShowPluginMentionsByLabel(t *testing.T) {
	h := &Harness{plugins: fakePluginMentions{"38|kit/finding:f1": {label: "limit 默认值不符"}}}
	if got := titleOf("", h.readableMentions(38, "复核 @{kit/finding:f1} 与 @{kit/finding:nope}")); got != "复核 @limit 默认值不符 与 @nope" {
		t.Fatalf("标题 = %q", got)
	}
}

// dirWorkspaces 的工作空间目录是给定的目录 (文件引用的测试用).
type dirWorkspaces struct {
	Workspaces
	dir string
}

func (w dirWorkspaces) Files(context.Context, int64, bool) (fsx.FS, error) {
	r, err := fsx.New(w.dir)
	if err != nil {
		return nil, err
	}
	return r, nil
}
func (w dirWorkspaces) OcellusRoot(context.Context, int64, bool) (*fsx.Root, error) {
	return fsx.New(w.dir)
}
func (w dirWorkspaces) OcellusPath(_ int64, rel string) string {
	return filepath.Join(w.dir, filepath.FromSlash(rel))
}

// 输入里的 @{file:路径}: 每个文件附一次带行号的内容 (同 Read), 读不到的 (不存在, 目录, 越出工作空间) 写进说明; 会话标题写 "@路径".
func TestFileMentionsAttachNumberedContent(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.md"), []byte("第一行\n第二行"), 0o644); err != nil {
		t.Fatal(err)
	}
	h := &Harness{workspaces: dirWorkspaces{dir: dir}}
	parts := h.mentionParts(7, "看 @{file:docs/a.md} 和 @{file:docs}, 还有 @{file:nope.txt} 与 @{file:../x}, 再看 @{file:docs/a.md}")
	if len(parts) != 3 {
		t.Fatalf("一个文件 (同 Claude Code 写成一次 Read 的两段) 加一句说明: %+v", parts)
	}
	if want := "<system-reminder><![CDATA[Called the Read tool with the following input: {\"file_path\":\"docs/a.md\"}]]></system-reminder>"; parts[0].Text != want {
		t.Fatalf("调用:\n%s\nwant\n%s", parts[0].Text, want)
	}
	if want := "<system-reminder><![CDATA[Result of calling the Read tool:\n1\t第一行\n2\t第二行]]></system-reminder>"; parts[1].Text != want {
		t.Fatalf("结果:\n%s\nwant\n%s", parts[1].Text, want)
	}
	note := parts[2].Text
	for _, s := range []string{"The user mentioned the files above", "@{file:path}", "docs (", "nope.txt (", "../x ("} {
		if !strings.Contains(note, s) {
			t.Fatalf("说明里要有 %q: %s", s, note)
		}
	}
	if got := plainMentions("看 @{file:docs/a.md}"); got != "看 @docs/a.md" {
		t.Fatalf("纯文字写路径: %q", got)
	}
}

// rootEnv 是在工作目录 root 里以会话 id 调用工具的环境 (本机执行, 不设范围); 工作空间目录也是 root.
type rootEnv struct {
	id   int64
	root *fsx.Root
}

func (e rootEnv) SessionID() int64                                     { return e.id }
func (rootEnv) WorkspaceID() int64                                     { return 7 }
func (rootEnv) OutputLimit() int                                       { return 30_000 }
func (rootEnv) LastSeen(context.Context, string) (string, bool, error) { return "", false, nil }
func (rootEnv) PublishOutput(context.Context, string)                  {}
func (e rootEnv) Workspace() tool.Workspace                            { return e }
func (e rootEnv) Root() *fsx.Root                                      { return e.root }
func (e rootEnv) Ocellus() *fsx.Root                                   { return e.root }
func (e rootEnv) OcellusPath(rel string) string {
	return filepath.Join(e.root.Dir, filepath.FromSlash(rel))
}
func (rootEnv) Box() *sandbox.Box { return nil }
func (e rootEnv) Files() fsx.FS {
	if e.root == nil {
		return nil
	}
	return e.root
}
func (rootEnv) Fetch(ctx context.Context, url string) (*web.Page, error) { return web.Get(ctx, url) }

// 输入里 @ 引用附上的文件记为这个会话看到过: 附上的 Read 结果那一段带 Seen, 路径的写法与 Read 一致 (先读后写按它比对).
func TestFileMentionsRecordTheSeenFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "docs", "a.md"), []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg := tool.NewRegistry()
	if err := fstools.Register(reg); err != nil {
		t.Fatal(err)
	}
	read, _ := reg.Get("Read")
	root, err := fsx.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	parts := mentionContext{workspaces: dirWorkspaces{dir: dir}}.parts(7, "看 @{file:./docs/a.md}")
	if len(parts) != 3 || parts[0].Seen != nil || parts[1].Seen == nil {
		t.Fatalf("the Read result part carries the seen file: %+v", parts)
	}
	res := read.Call(context.Background(), rootEnv{5, root}, []byte(`{"file_path":"docs/a.md"}`))
	if res.Seen == nil || *res.Seen != (tool.Seen{Path: parts[1].Seen.Path, Sum: parts[1].Seen.Sum}) {
		t.Fatalf("the same path and sum as Read: %+v vs %+v", res.Seen, parts[1].Seen)
	}
}

// 全局提示里写到的宿主引用种类都在 coreMentionKinds 里: 插件短名撞上任何一个都退回全名.
func TestCoreMentionKindsCoverTheGlobalPrompt(t *testing.T) {
	for _, m := range regexp.MustCompile(`@\{([a-z]+):`).FindAllStringSubmatch(mentionPrompt, -1) {
		if !coreMentionKinds[m[1]] {
			t.Errorf("全局提示写了 @{%s:...}, coreMentionKinds 里没有它", m[1])
		}
	}
}
