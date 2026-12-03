package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime"
	"mime/multipart"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 文件区的接口 (@docs/runtime/workspace.md): 经 fsx 浏览与编辑文件, 路径规则同文件工具; 工作空间不存在是 404, 只是查看不会建出目录.

// filesFixture 是工作空间 1 存在 (工作空间 99 不存在) 的文件区: Workspace 根目录在临时目录里, 工作空间 1 的目录还没建出来.
type filesFixture struct {
	h    *Handler
	prov *workspace.Provider
}

func newFilesFixture(t *testing.T) *filesFixture {
	t.Helper()
	prov := &workspace.Provider{Root: t.TempDir()}
	h := &Handler{Workspace: prov, LookupWorkspace: workspaces(1)}
	return &filesFixture{h: h, prov: prov}
}

func TestFilesUseSelectedAbsoluteDirectoryAndDefaultToFirst(t *testing.T) {
	f := newFilesFixture(t)
	first, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	second, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.prov.External.SetWorkspace(1, first, second)
	file := filepath.Join(second, "note.txt")
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": file, "kind": "file"}), 201)
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": file, "content": "second"}), 200)
	entries := data[[]fsx.Entry](t, f.req("GET", "/workspaces/1/files?path="+url.QueryEscape(second), nil))
	if len(entries) != 1 || entries[0].Path != filepath.ToSlash(file) {
		t.Fatalf("secondary directory: %+v", entries)
	}
	renamed := filepath.Join(second, "renamed.txt")
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": file, "to": renamed}), 200)
	want(t, f.upload(t, second, map[string][]byte{"upload.txt": []byte("uploaded")}), 200)
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "default.txt", "kind": "file"}), 201)
	for _, path := range []string{renamed, filepath.Join(second, "upload.txt"), filepath.Join(first, "default.txt")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("missing %s: %v", path, err)
		}
	}
	for _, path := range []string{filepath.Join(first, "note.txt"), filepath.Join(first, "upload.txt"), f.prov.ManagedDir(1)} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("unexpected fallback or destination %s: %v", path, err)
		}
	}
}

func (f *filesFixture) dir() string { return f.prov.Dir(1) }

func (f *filesFixture) req(method, target string, body any) *httptest.ResponseRecorder {
	var rd *bytes.Reader
	switch b := body.(type) {
	case nil:
		rd = bytes.NewReader(nil)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		raw, _ := json.Marshal(b)
		rd = bytes.NewReader(raw)
	}
	r := httptest.NewRequest(method, target, rd)
	w := httptest.NewRecorder()
	f.h.Routes().ServeHTTP(w, r)
	return w
}

// data 取成功响应的 data.
func data[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var out struct {
		Code int `json:"code"`
		Data T   `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v\n%s", err, w.Body.String())
	}
	return out.Data
}

func want(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, 想要 %d: %s", w.Code, status, w.Body.String())
	}
}

func (f *filesFixture) upload(t *testing.T, dir string, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("dir", dir)
	for name, content := range files {
		part, err := mw.CreateFormFile("files", name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(content)
	}
	_ = mw.Close()
	r := httptest.NewRequest("POST", "/workspaces/1/upload", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	f.h.Routes().ServeHTTP(w, r)
	return w
}

func q(path string) string { return url.QueryEscape(path) }

func TestFileAreaLifecycle(t *testing.T) {
	f := newFilesFixture(t)

	// 工作空间存在但目录还没建出来: 列根目录是空的, 读和删什么都没有; 只是查看不建出目录.
	w := f.req("GET", "/workspaces/1/files", nil)
	want(t, w, 200)
	if entries := data[[]fsx.Entry](t, w); entries == nil || len(entries) != 0 || !strings.Contains(w.Body.String(), `"data":[]`) {
		t.Fatalf("空目录是 []: %s", w.Body.String())
	}
	want(t, f.req("GET", "/workspaces/1/files?path=sub", nil), 404)
	want(t, f.req("GET", "/workspaces/1/file?path=a.txt", nil), 404)
	want(t, f.req("GET", "/workspaces/1/raw?path=a.png", nil), 404)
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "a", "to": "b"}), 404)
	want(t, f.req("DELETE", "/workspaces/1/file?path=a.txt", nil), 200)
	if _, err := os.Stat(f.dir()); !os.IsNotExist(err) {
		t.Fatalf("只是查看不该建出目录: %v", err)
	}

	// 新建目录与文件; 名字已经存在是 409.
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "docs", "kind": "dir"}), 201)
	w = f.req("POST", "/workspaces/1/files", map[string]string{"path": "docs/a.md", "kind": "file"})
	want(t, w, 201)
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "docs/a.md", "kind": "file"}), 409)
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "docs", "kind": "dir"}), 409)
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "x", "kind": "pipe"}), 400)
	if _, err := os.Stat(filepath.Join(f.dir(), ".gitignore")); err != nil {
		t.Fatalf("目录按 Workspace 的惯例初始化: %v", err)
	}

	// 写与读.
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": "docs/a.md", "content": "# 标题\n正文"}), 200)
	read := data[struct {
		Path    string  `json:"path"`
		Size    int64   `json:"size"`
		Content *string `json:"content"`
	}](t, f.req("GET", "/workspaces/1/file?path=docs/a.md", nil))
	if read.Path != "docs/a.md" || read.Content == nil || *read.Content != "# 标题\n正文" || read.Size != int64(len("# 标题\n正文")) {
		t.Fatalf("读到的: %+v", read)
	}
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": "new/deep/b.txt", "content": "x"}), 200) // 自动建父目录
	want(t, f.req("GET", "/workspaces/1/file?path=docs", nil), 400)                                               // 目录不是文件
	want(t, f.req("GET", "/workspaces/1/file?path=nope.txt", nil), 404)
	big := strings.Repeat("a", fsx.MaxPreview+1)
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": "big.txt", "content": big}), 413)

	// 列目录: 目录在前; 路径是相对根目录的.
	entries := data[[]fsx.Entry](t, f.req("GET", "/workspaces/1/files?path=docs", nil))
	if len(entries) != 1 || entries[0].Name != "a.md" || entries[0].Path != "docs/a.md" || entries[0].Kind != "file" {
		t.Fatalf("docs 里的: %+v", entries)
	}
	top := data[[]fsx.Entry](t, f.req("GET", "/workspaces/1/files", nil))
	if len(top) < 2 || top[0].Kind != "dir" {
		t.Fatalf("根目录: %+v", top)
	}
	for _, e := range top {
		if e.Name == ".git" {
			t.Fatalf("不列 .git")
		}
	}

	// 上传: dir 是目标目录; 文件名只取最后一段; 二进制的内容预览是 null; 同名覆盖.
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 64)...)
	w = f.upload(t, "up", map[string][]byte{"pic.png": png, `..\..\evil.txt`: []byte("evil")})
	want(t, w, 200)
	uploaded := data[struct {
		Uploaded []string `json:"uploaded"`
	}](t, w).Uploaded
	if len(uploaded) != 2 {
		t.Fatalf("上传的: %v", uploaded)
	}
	if b, err := os.ReadFile(filepath.Join(f.dir(), "up", "evil.txt")); err != nil || string(b) != "evil" {
		t.Fatalf("文件名带路径只取最后一段: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(f.dir(), "evil.txt")); err == nil {
		t.Fatal("文件名里的 .. 不能把文件带出目标目录")
	}
	bin := data[struct {
		Size    int64   `json:"size"`
		Content *string `json:"content"`
	}](t, f.req("GET", "/workspaces/1/file?path=up/pic.png", nil))
	if bin.Content != nil || bin.Size != int64(len(png)) {
		t.Fatalf("二进制文件的 content 是 null: %+v", bin)
	}
	want(t, f.upload(t, "up", map[string][]byte{"pic.png": []byte("v2")}), 200)
	if b, _ := os.ReadFile(filepath.Join(f.dir(), "up", "pic.png")); string(b) != "v2" {
		t.Fatalf("同名覆盖: %q", b)
	}
	want(t, f.upload(t, "up", map[string][]byte{"huge.bin": bytes.Repeat([]byte{1}, fsx.MaxUpload+1)}), 413)
	if _, err := os.Stat(filepath.Join(f.dir(), "up", "huge.bin")); err == nil {
		t.Fatal("超过上限的文件不写")
	}
	{ // 没有 files
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		_ = mw.WriteField("dir", "up")
		_ = mw.Close()
		r := httptest.NewRequest("POST", "/workspaces/1/upload", &buf)
		r.Header.Set("Content-Type", mw.FormDataContentType())
		w := httptest.NewRecorder()
		f.h.Routes().ServeHTTP(w, r)
		want(t, w, 400)
	}
	{ // 不是 multipart
		w := f.req("POST", "/workspaces/1/upload", map[string]string{"dir": "up"})
		want(t, w, 400)
	}

	// raw: 图片按扩展名给类型, 其余一律 octet-stream; 禁止嗅探, 沙箱化.
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": "page.html", "content": "<script>alert(1)</script>"}), 200)
	w = f.req("GET", "/workspaces/1/raw?path=up/pic.png", nil)
	want(t, w, 200)
	if ct := w.Header().Get("Content-Type"); ct != "image/png" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("图片的响应头: %v", w.Header())
	}
	w = f.req("GET", "/workspaces/1/raw?path=page.html", nil)
	want(t, w, 200)
	if w.Header().Get("Content-Type") != "application/octet-stream" || w.Body.String() != "<script>alert(1)</script>" {
		t.Fatalf("非图片不能当页面: %v", w.Header())
	}
	if err := os.WriteFile(filepath.Join(f.dir(), "huge.png"), bytes.Repeat([]byte{1}, fsx.MaxImage+1), 0o644); err != nil {
		t.Fatal(err)
	}
	want(t, f.req("GET", "/workspaces/1/raw?path=huge.png", nil), 413)
	want(t, f.req("GET", "/workspaces/1/raw?path=docs", nil), 400)

	// download: 比 raw 的上限大, 当附件交出 (文件名照原样, 非 ASCII 的按 RFC 2231), 同样禁止嗅探与沙箱化; 目录不能下载.
	if err := os.WriteFile(filepath.Join(f.dir(), "报告 1.html"), []byte("<b>x</b>"), 0o644); err != nil {
		t.Fatal(err)
	}
	w = f.req("GET", "/workspaces/1/download?path=huge.png", nil)
	want(t, w, 200)
	if w.Header().Get("Content-Disposition") != `attachment; filename=huge.png` || w.Body.Len() != fsx.MaxImage+1 {
		t.Fatalf("下载的响应头: %v", w.Header())
	}
	w = f.req("GET", "/workspaces/1/download?path="+url.QueryEscape("报告 1.html"), nil)
	want(t, w, 200)
	if _, params, err := mime.ParseMediaType(w.Header().Get("Content-Disposition")); err != nil || params["filename"] != "报告 1.html" {
		t.Fatalf("非 ASCII 的文件名: %q %v", w.Header().Get("Content-Disposition"), err)
	}
	if w.Header().Get("Content-Type") != "application/octet-stream" || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Fatalf("下载不能当页面: %v", w.Header())
	}
	want(t, f.req("GET", "/workspaces/1/download?path=docs", nil), 400)
	want(t, f.req("GET", "/workspaces/1/download?path=none.bin", nil), 404)

	// 移动 / 重命名: 目标已经存在是 409, 源不存在是 404.
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "docs/a.md", "to": "docs/b.md"}), 200)
	want(t, f.req("GET", "/workspaces/1/file?path=docs/a.md", nil), 404)
	want(t, f.req("GET", "/workspaces/1/file?path=docs/b.md", nil), 200)
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "docs/b.md", "to": "page.html"}), 409)
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "docs/none.md", "to": "x.md"}), 404)

	// 删除: 目录连同里面的内容; 不存在不算错.
	want(t, f.req("DELETE", "/workspaces/1/file?path=docs", nil), 200)
	want(t, f.req("GET", "/workspaces/1/files?path=docs", nil), 404)
	want(t, f.req("DELETE", "/workspaces/1/file?path=docs", nil), 200)
	want(t, f.req("DELETE", "/workspaces/1/file?path=", nil), 400) // 不能删根目录
}

// 工作空间不存在: 每个接口都是 404, 而且不会因为这次请求建出它的目录 (写入类的也一样).
func TestFileAreaOfAMissingWorkspaceIsNotFoundAndCreatesNothing(t *testing.T) {
	f := newFilesFixture(t)
	reqs := []struct {
		method, target string
		body           any
	}{
		{"GET", "/workspaces/99/files", nil},
		{"POST", "/workspaces/99/files", map[string]string{"path": "a", "kind": "dir"}},
		{"GET", "/workspaces/99/file?path=a", nil},
		{"PUT", "/workspaces/99/file", map[string]string{"path": "a", "content": "x"}},
		{"DELETE", "/workspaces/99/file?path=a", nil},
		{"POST", "/workspaces/99/move", map[string]string{"from": "a", "to": "b"}},
		{"GET", "/workspaces/99/raw?path=a", nil},
	}
	for _, c := range reqs {
		if w := f.req(c.method, c.target, c.body); w.Code != 404 {
			t.Errorf("%s %s: status = %d, body = %s", c.method, c.target, w.Code, w.Body.String())
		}
	}
	want(t, f.upload(t, "", map[string][]byte{"a.txt": []byte("x")}), 200) // 工作空间 1 存在
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, _ := mw.CreateFormFile("files", "a.txt")
	_, _ = part.Write([]byte("x"))
	_ = mw.Close()
	r := httptest.NewRequest("POST", "/workspaces/99/upload", &buf)
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	f.h.Routes().ServeHTTP(w, r)
	want(t, w, 404)
	if _, err := os.Stat(f.prov.Dir(99)); !os.IsNotExist(err) {
		t.Fatalf("工作空间不存在时不该建出目录: %v", err)
	}
	for _, bad := range []string{"abc", "0", "-1"} {
		want(t, f.req("GET", "/workspaces/"+bad+"/files", nil), 400)
	}
	// 工作空间是否存在查不出来是 500, 不当成不存在.
	f.h.LookupWorkspace = func(context.Context, int64) (bool, error) { return false, fmt.Errorf("内核暂时不可用") }
	want(t, f.req("GET", "/workspaces/1/files", nil), 500)
}

// 文件区的路径规则和文件工具是同一条 (fsx.Reach): 工作空间里的用工作空间的根, 别处的按文件系统里的实际位置, 结果写成绝对路径;
// 符号链接先解开. 删除与移动操作的是链接本身. 工作空间的 .git 同别的目录一样能改.
func TestFileAreaReachesPathsLikeTheFileTools(t *testing.T) {
	f := newFilesFixture(t)
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": "inside", "kind": "dir"}), 201)
	other, err := filepath.EvalSymlinks(t.TempDir()) // macOS 的临时目录在 /private 下, 结果里是解开之后的写法
	if err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(other, "note.txt")
	if err := os.WriteFile(note, []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, filepath.Join(f.dir(), "dirlink")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(note, filepath.Join(f.dir(), "link.txt")); err != nil {
		t.Fatal(err)
	}

	// 读: 绝对路径, .. 出去的, 经符号链接的, 都读到外面的文件, 路径写成绝对路径.
	for _, p := range []string{note, "dirlink/note.txt", "link.txt", "inside/../dirlink/note.txt"} {
		w := f.req("GET", "/workspaces/1/file?path="+q(p), nil)
		want(t, w, 200)
		got := data[struct {
			Path    string  `json:"path"`
			Content *string `json:"content"`
		}](t, w)
		if got.Path != note || got.Content == nil || *got.Content != "alpha" {
			t.Fatalf("读 %q = %+v, 想要 %s 与 alpha", p, got, note)
		}
	}
	want(t, f.req("GET", "/workspaces/1/raw?path="+q(note), nil), 200)

	// 列外面的目录: 每项的路径是绝对路径, 接着点进去仍到得了.
	entries := data[[]fsx.Entry](t, f.req("GET", "/workspaces/1/files?path="+q(other), nil))
	if len(entries) != 1 || entries[0].Path != note {
		t.Fatalf("列 %s = %+v, 想要 %s", other, entries, note)
	}

	// 写, 新建, 上传, 移动 (同一边), 删除: 落在外面的真实位置.
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": note, "content": "beta"}), 200)
	if b, _ := os.ReadFile(note); string(b) != "beta" {
		t.Fatalf("写外面的文件 = %q", b)
	}
	want(t, f.req("POST", "/workspaces/1/files", map[string]string{"path": filepath.Join(other, "sub"), "kind": "dir"}), 201)
	want(t, f.upload(t, filepath.Join(other, "sub"), map[string][]byte{"up.txt": []byte("up")}), 200)
	if b, _ := os.ReadFile(filepath.Join(other, "sub", "up.txt")); string(b) != "up" {
		t.Fatalf("上传到外面的目录 = %q", b)
	}
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": filepath.Join(other, "sub", "up.txt"), "to": filepath.Join(other, "moved.txt")}), 200)
	if _, err := os.Stat(filepath.Join(other, "moved.txt")); err != nil {
		t.Fatalf("外面的移动没有落地: %v", err)
	}
	// 跨工作空间内外移动要拆成复制再删除, 不在这里做.
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "inside", "to": filepath.Join(other, "inside")}), 400)

	// 删除一个符号链接删的是链接本身, 不碰它指向的东西.
	want(t, f.req("DELETE", "/workspaces/1/file?path=link.txt", nil), 200)
	want(t, f.req("DELETE", "/workspaces/1/file?path=dirlink", nil), 200)
	if b, _ := os.ReadFile(note); string(b) != "beta" {
		t.Fatalf("删链接不该动它指向的文件: %q", b)
	}
	if _, err := os.Lstat(filepath.Join(f.dir(), "link.txt")); err == nil {
		t.Fatal("链接本身还在")
	}
	want(t, f.req("DELETE", "/workspaces/1/file?path="+q(filepath.Join(other, "moved.txt")), nil), 200)
	if _, err := os.Stat(filepath.Join(other, "moved.txt")); err == nil {
		t.Fatal("外面的文件没有删掉")
	}

	// 工作空间自己的 .git 照常能改.
	if err := os.MkdirAll(filepath.Join(f.dir(), ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	want(t, f.req("PUT", "/workspaces/1/file", map[string]string{"path": ".git/config", "content": "[core]\n"}), 200)
	want(t, f.req("POST", "/workspaces/1/move", map[string]string{"from": "inside", "to": ".git/inside"}), 200)
	want(t, f.req("DELETE", "/workspaces/1/file?path=.git", nil), 200)
}

func TestFileErrorsMapErrorsByKind(t *testing.T) {
	root, err := fsx.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _, notFile := root.Read(".", 0, 0, 0)
	for err, status := range map[error]int{
		fsx.ErrNotExist: 404, fmt.Errorf("x: %w", fsx.ErrExist): 409, fmt.Errorf("%w (1 byte)", fsx.ErrTooLarge): 413,
		fsx.ErrOutside: 400, notFile: 400,
		&os.PathError{Op: "write", Path: "x", Err: syscall.ENOSPC}: 500, // 磁盘满是服务端的问题
	} {
		w := httptest.NewRecorder()
		FileErrors.Fail(w, err)
		if w.Code != status {
			t.Errorf("%v: status = %d, 想要 %d", err, w.Code, status)
		}
	}
	for in, want := range map[string]string{"a.txt": "a.txt", "dir/a.txt": "a.txt", `C:\x\a.txt`: "a.txt", "..": "", ".": "", "": "", "a/..": ""} {
		if got := uploadName(in); got != want {
			t.Errorf("uploadName(%q) = %q, 想要 %q", in, got, want)
		}
	}
}
