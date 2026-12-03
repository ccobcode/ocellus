package webfetch

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// ws 是假的工作空间: 工作目录与工作空间目录 (ocellusDir) 都在宿主机上.
type ws struct{ root, ocellus *fsx.Root }

func (w ws) Root() *fsx.Root    { return w.root }
func (w ws) Ocellus() *fsx.Root { return w.ocellus }
func (w ws) OcellusPath(rel string) string {
	return filepath.Join(w.ocellus.Dir, filepath.FromSlash(rel))
}
func (w ws) Box() *sandbox.Box { return nil }
func (w ws) Files() fsx.FS {
	if w.root == nil {
		return nil
	}
	return w.root
}
func (ws) Fetch(ctx context.Context, url string) (*web.Page, error) { return web.Get(ctx, url) }
func (w ws) SessionID() int64                                       { return 1 }
func (w ws) WorkspaceID() int64                                     { return 1 }
func (ws) OutputLimit() int                                         { return 30_000 }
func (ws) LastSeen(context.Context, string) (string, bool, error)   { return "", false, nil }
func (ws) PublishOutput(context.Context, string)                    {}
func (w ws) Workspace() tool.Workspace                              { return w }

func run(t *testing.T, d tool.Def, env tool.Env, in string) tool.Result {
	t.Helper()
	return d.Call(context.Background(), env, json.RawMessage(in))
}

// newEnv 建一个假的工作空间, 返回它和工作空间目录.
func newEnv(t *testing.T) (ws, string) {
	work, ocellusDir := t.TempDir(), t.TempDir()
	return ws{root: &fsx.Root{Dir: work}, ocellus: &fsx.Root{Dir: ocellusDir}}, ocellusDir
}

// asker 是假的单轮调用: 记下会话与提示, 回答固定的一句.
type asker struct {
	session int64
	prompt  string
	calls   int
}

func (a *asker) ask(_ context.Context, sessionID int64, prompt string) (string, error) {
	a.session, a.prompt = sessionID, prompt
	a.calls++
	return "ANSWER", nil
}

// 网页转成 Markdown, 连同 prompt 按 Claude Code 的写法交给会话自己的单轮调用, 结果就是它的回答.
func TestFetchAnswersThePromptAboutThePage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><head><title>Hi &amp; there</title><script>evil()</script></head><body><h1>Head</h1><p>Some <b>bold</b> text</p></body></html>`))
	}))
	defer srv.Close()
	env, _ := newEnv(t)
	a := &asker{}
	res := run(t, def(a.ask), env, `{"url":"`+srv.URL+`","prompt":"What is bold?"}`)
	if res.IsError || res.Output != "ANSWER" || a.session != 1 {
		t.Fatalf("the answer of the session's model: %+v (session %d)", res, a.session)
	}
	want := "\nWeb page content:\n---\n# Head\n\nSome **bold** text\n---\n\nWhat is bold?\n\nProvide a concise response based only on the content above. In your response:\n"
	if !strings.HasPrefix(a.prompt, want) || !strings.HasSuffix(a.prompt, "Never produce or reproduce exact song lyrics.\n") || strings.Contains(a.prompt, "evil") {
		t.Fatalf("prompt:\n%s", a.prompt)
	}
}

// 超过 maxContent 的内容截掉再交给单轮调用 (同 Claude Code), 全文存进工作空间目录, 结果写它的绝对路径.
func TestLongContentIsTruncatedAndSaved(t *testing.T) {
	body := strings.Repeat("abcdefghij\n", maxContent/10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	env, dir := newEnv(t)
	a := &asker{}
	res := run(t, def(a.ask), env, `{"url":"`+srv.URL+`/a.txt","prompt":"p"}`)
	if res.IsError || !strings.HasPrefix(res.Output, "ANSWER\n\n(The page is ") || !strings.Contains(res.Output, "saved at "+filepath.Join(dir, Dir)+"/") {
		t.Fatalf("result: %s", res.Output)
	}
	if !strings.Contains(a.prompt, "\n\n[Content truncated due to length...]\n---\n") {
		t.Fatalf("the model gets the start, marked as truncated: %.200q", a.prompt[len(a.prompt)-600:])
	}
	matches, _ := filepath.Glob(filepath.Join(dir, Dir, "*.md"))
	if len(matches) != 1 {
		t.Fatalf("one file is saved: %v", matches)
	}
	if raw, _ := os.ReadFile(matches[0]); strings.TrimSpace(string(raw)) != strings.TrimSpace(body) {
		t.Fatal("the saved file is the whole text")
	}
}

// 单轮调用的回答在工具输出的预算之内: 长的截短, 末尾全文的去处照常留着.
func TestTheAnswerStaysWithinTheOutputBudget(t *testing.T) {
	body := strings.Repeat("abcdefghij\n", maxContent/10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	env, dir := newEnv(t)
	long := func(context.Context, int64, string) (string, error) { return strings.Repeat("y", 40_000), nil }
	res := run(t, def(long), env, `{"url":"`+srv.URL+`/a.txt","prompt":"p"}`)
	if res.IsError || utf8.RuneCountInString(res.Output) > env.OutputLimit() || !strings.Contains(res.Output, "y…\n\n(The page is ") ||
		!strings.Contains(res.Output, "saved at "+filepath.Join(dir, Dir)+"/") {
		t.Fatalf("result (%d characters): %.300s", utf8.RuneCountInString(res.Output), res.Output[len(res.Output)-300:])
	}
}

// 网页短 (没有存全文) 而回答长: 截在预算之内, 末尾说明怎么要其余的.
func TestAClippedAnswerSaysHowToGetTheRest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("short page"))
	}))
	defer srv.Close()
	env, _ := newEnv(t)
	long := func(context.Context, int64, string) (string, error) { return strings.Repeat("y", 40_000), nil }
	res := run(t, def(long), env, `{"url":"`+srv.URL+`/a.txt","prompt":"p"}`)
	if res.IsError || utf8.RuneCountInString(res.Output) > env.OutputLimit() ||
		!strings.HasSuffix(res.Output, "y…\n\n(The answer is clipped to the 30000-character tool output limit; for the rest, run WebFetch again with a narrower prompt.)") {
		t.Fatalf("result (%d characters): %.300s", utf8.RuneCountInString(res.Output), res.Output[len(res.Output)-300:])
	}
}

// 二进制内容不交给模型: 存进工作空间目录, 结果写它的绝对路径.
func TestBinaryIsSavedAndReported(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\n0000")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(png)
	}))
	defer srv.Close()
	env, dir := newEnv(t)
	a := &asker{}
	res := run(t, def(a.ask), env, `{"url":"`+srv.URL+`/logo.png","prompt":"p"}`)
	if res.IsError || !strings.HasPrefix(res.Output, "Binary content (image/png, 0.0 KB) saved to "+filepath.Join(dir, Dir)+"/") || !strings.HasSuffix(res.Output, ". View it with Read.") || a.calls != 0 {
		t.Fatalf("result: %s (model calls %d)", res.Output, a.calls)
	}
	if m, _ := filepath.Glob(filepath.Join(dir, Dir, "*.png")); len(m) != 1 {
		t.Fatalf("one png is saved: %v", m)
	}
}

// 4xx / 5xx 是错误结果, 不调模型.
func TestErrorStatusIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("no such page"))
	}))
	defer srv.Close()
	env, _ := newEnv(t)
	a := &asker{}
	res := run(t, def(a.ask), env, `{"url":"`+srv.URL+`","prompt":"p"}`)
	if !res.IsError || res.Output != "Request failed with status 404 Not Found" || a.calls != 0 {
		t.Fatalf("%+v (model calls %d)", res, a.calls)
	}
}

// 单轮调用失败是错误结果.
func TestAFailedAnswerIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("text")) }))
	defer srv.Close()
	env, _ := newEnv(t)
	fail := func(context.Context, int64, string) (string, error) { return "", errors.New("no model") }
	if res := run(t, def(fail), env, `{"url":"`+srv.URL+`","prompt":"p"}`); !res.IsError || !strings.Contains(res.Output, "no model") {
		t.Fatalf("%+v", res)
	}
}

// 字符集: 声明了的按声明, 没声明的 HTML 看 <meta>, 其余按 UTF-8 (BOM 优先). 前 1 KB 全是 ASCII, 中文在后面的也不乱码.
func TestDecodeCharset(t *testing.T) {
	pad := strings.Repeat("x", 2000)
	gbk := "\xd6\xd0\xce\xc4" // GBK 的 "中文"
	for _, c := range []struct {
		name, ctype, body string
		html              bool
		want              string
	}{
		{"json without charset", "application/json", `{"pad":"` + pad + `","v":"中文"}`, false, `"v":"中文"`},
		{"markdown without charset", "text/markdown", "# " + pad + "\n\n中文", false, "\n\n中文"},
		{"plain with BOM", "text/plain", "\xef\xbb\xbf中文", false, "中文"},
		{"declared gbk", "text/plain; charset=gbk", gbk, false, "中文"},
		{"unknown charset", "text/plain; charset=nope", "中文", false, "中文"},
		{"html without meta", "text/html", "<p>" + pad + "</p><p>中文</p>", true, "<p>中文</p>"},
		{"html meta gbk", "text/html", `<meta charset="gbk"><p>` + gbk + "</p>", true, "<p>中文</p>"},
		{"html declared gbk", "text/html; charset=GBK", "<p>" + gbk + "</p>", true, "<p>中文</p>"},
	} {
		got, err := decode([]byte(c.body), c.ctype, c.html)
		if err != nil || !strings.Contains(got, c.want) || strings.HasPrefix(got, "\xef\xbb\xbf") {
			t.Errorf("%s: %.80q (%v), want %q", c.name, got, err, c.want)
		}
	}
}
