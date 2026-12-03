package fstools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/ccobcode/ocellus/runtime/internal/agent/tool"
	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
	"github.com/ccobcode/ocellus/runtime/internal/editor/layout"
	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
	"github.com/ccobcode/ocellus/runtime/internal/editor/web"
)

// testWS 是假的工作空间: 工作目录 root, 工作空间目录 ocellusDir (为空时用 root), 执行环境 box.
type testWS struct {
	root, ocellus *fsx.Root
	box           *sandbox.Box
}

func (w testWS) Root() *fsx.Root { return w.root }
func (w testWS) Ocellus() *fsx.Root {
	if w.ocellus == nil {
		return w.root
	}
	return w.ocellus
}
func (w testWS) OcellusPath(rel string) string {
	return filepath.Join(w.Ocellus().Dir, filepath.FromSlash(rel))
}
func (w testWS) Box() *sandbox.Box { return w.box }
func (w testWS) Files() fsx.FS {
	if w.root == nil {
		return nil
	}
	return w.root
}
func (testWS) Fetch(ctx context.Context, url string) (*web.Page, error) { return web.Get(ctx, url) }

type testEnv struct {
	ws      testWS
	session int64
	// limit 是工具输出的预算; 0 用缺省的 30000.
	limit int
}

func (e testEnv) SessionID() int64                    { return e.session }
func (testEnv) WorkspaceID() int64                    { return 1 }
func (e testEnv) Workspace() tool.Workspace           { return e.ws }
func (e testEnv) OutputLimit() int                    { return cmp.Or(e.limit, 30_000) }
func (testEnv) PublishOutput(context.Context, string) {}

// LastSeen 读 seenLog: 测试里替 Harness 记下的结果.
func (e testEnv) LastSeen(_ context.Context, path string) (string, bool, error) {
	seenMu.Lock()
	defer seenMu.Unlock()
	sum, ok := seenLog[seenKey{e.session, path}]
	return sum, ok, nil
}

// seenLog 是测试里替会话的历史记下的看到过的文件 (Harness 把结果的 Seen 随结果落库): callEnv 每次调用之后记上.
// 各用例的文件在各自的临时目录里, 记录互不相干.
var (
	seenMu  sync.Mutex
	seenLog = map[seenKey]string{}
)

type seenKey struct {
	session int64
	path    string
}

func call(t *testing.T, ctx context.Context, name, input string, root *fsx.Root) tool.Result {
	t.Helper()
	return callIn(t, ctx, name, input, testWS{root: root})
}

// callIn 在工作空间 ws (目录根与执行环境) 里以会话 1 调用一个文件工具.
func callIn(t *testing.T, ctx context.Context, name, input string, ws testWS) tool.Result {
	t.Helper()
	return callAs(t, ctx, 1, name, input, ws)
}

// callAs 以会话 session 调用一个文件工具.
func callAs(t *testing.T, ctx context.Context, session int64, name, input string, ws testWS) tool.Result {
	t.Helper()
	return callEnv(t, ctx, name, input, testEnv{ws: ws, session: session})
}

// callEnv 在 env 里调用一个文件工具.
func callEnv(t *testing.T, ctx context.Context, name, input string, env testEnv) tool.Result {
	t.Helper()
	reg := tool.NewRegistry()
	if err := Register(reg); err != nil {
		t.Fatal(err)
	}
	d, ok := reg.Get(name)
	if !ok {
		t.Fatalf("没有工具 %s", name)
	}
	res := d.Call(ctx, env, json.RawMessage(input))
	if res.Seen != nil {
		seenMu.Lock()
		seenLog[seenKey{env.session, res.Seen.Path}] = res.Seen.Sum
		seenMu.Unlock()
	}
	return res
}

// Glob / Grep 工具把调用的 ctx 传进遍历 (ctx 结束立即停止, 以错误结果返回), 遍历被截断时在结果里说明.
func TestGlobAndGrepToolsHonourTheContextAndReportTruncation(t *testing.T) {
	dir := t.TempDir()
	rt, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.WriteFile("a.txt", []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 比层数上限 (fsx.MaxDepth) 更深的目录, 底下有一个文件.
	cur := rt
	for i := 0; i < fsx.MaxDepth+5; i++ {
		if err := cur.Mkdir("d", 0o755); err != nil {
			t.Fatal(err)
		}
		next, err := cur.OpenRoot("d")
		if err != nil {
			t.Fatal(err)
		}
		if cur != rt {
			cur.Close()
		}
		cur = next
	}
	if err := cur.WriteFile("deep.txt", []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cur.Close()
	root, err := fsx.New(filepath.Clean(dir))
	if err != nil {
		t.Fatal(err)
	}

	for name, input := range map[string]string{
		"Glob": `{"pattern":"*.txt"}`,
		"Grep": `{"pattern":"needle"}`,
	} {
		res := call(t, context.Background(), name, input, root)
		if res.IsError || !strings.Contains(res.Output, "a.txt") || !strings.Contains(res.Output, "Results are incomplete") || !strings.Contains(res.Output, "levels") {
			t.Fatalf("%s 应当带上截断说明: %+v", name, res)
		}
		if strings.Contains(res.Output, "deep.txt") {
			t.Fatalf("%s 不该越过层数上限: %+v", name, res)
		}
		dead, cancel := context.WithCancel(context.Background())
		cancel()
		if res := call(t, dead, name, input, root); !res.IsError || !strings.Contains(res.Output, "context canceled") {
			t.Fatalf("%s 的 ctx 已结束, 应当立即以错误返回: %+v", name, res)
		}
	}
}

// Glob / Grep 的 path 指向一个文件时要搜这个文件本身, 不能报成"没有匹配" (遍历器只认目录).
func TestGlobAndGrepAcceptAFilePath(t *testing.T) {
	dir := t.TempDir()
	rt, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Close()
	if err := rt.WriteFile("a.txt", []byte("needle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.New(filepath.Clean(dir))
	if err != nil {
		t.Fatal(err)
	}
	for name, input := range map[string]string{
		"Glob": `{"pattern":"a.txt","path":"a.txt"}`,
		"Grep": `{"pattern":"needle","path":"a.txt"}`,
	} {
		res := call(t, context.Background(), name, input, root)
		if res.IsError || !strings.Contains(res.Output, "a.txt") {
			t.Fatalf("%s 的 path 指向文件时应搜这个文件: %+v", name, res)
		}
	}
}

// Read 读图片与 PDF: 内容冻结成工作空间目录里的快照, 结果带快照的绝对路径与类型; 扩展名是图片但内容不是的报错; 文本带行号.
func TestReadReturnsImagesAndPDFsAsMedia(t *testing.T) {
	dir := t.TempDir()
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	for name, data := range map[string][]byte{"a.png": png, "b.pdf": []byte("%PDF-1.4"), "fake.png": []byte("hello"), "c.txt": []byte("x\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	root := &fsx.Root{Dir: dir}
	ctx := context.Background()
	res := call(t, ctx, "Read", `{"file_path":"a.png"}`, root)
	if res.IsError || len(res.Media) != 1 || res.Media[0].MediaType != "image/png" || !strings.HasPrefix(res.Media[0].Path, filepath.Join(dir, layout.Media)+"/") ||
		!strings.HasSuffix(res.Media[0].Path, ".png") || !strings.HasPrefix(res.Output, "a.png (image/png") {
		t.Fatalf("图片作为 media 交回: %+v", res)
	}
	if again := call(t, ctx, "Read", `{"file_path":"a.png"}`, root); again.Media[0].Path != res.Media[0].Path {
		t.Fatalf("同样的内容只存一份: %+v", again)
	}
	if res := call(t, ctx, "Read", `{"file_path":"b.pdf"}`, root); res.IsError || len(res.Media) != 1 || res.Media[0].MediaType != "application/pdf" {
		t.Fatalf("PDF 作为 media 交回: %+v", res)
	}
	if res := call(t, ctx, "Read", `{"file_path":"fake.png"}`, root); !res.IsError || len(res.Media) != 0 {
		t.Fatalf("内容不是图片的报错: %+v", res)
	}
	if res := call(t, ctx, "Read", `{"file_path":"c.txt"}`, root); res.IsError || len(res.Media) != 0 || !strings.Contains(res.Output, "1\tx") {
		t.Fatalf("文本带行号: %+v", res)
	}
}

// 工作目录外的图片也冻结进工作空间目录的快照: 之后原文件改了, 按 media 的路径读回来的仍是读的时候的内容.
func TestReadMediaIsFrozenWhenItIsRead(t *testing.T) {
	work, ocellusDir := filepath.Join(t.TempDir(), "work"), t.TempDir()
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	png := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	pic := filepath.Join(other, "pic.png")
	if err := os.WriteFile(pic, png, 0o644); err != nil {
		t.Fatal(err)
	}
	ws := testWS{root: &fsx.Root{Dir: work}, ocellus: &fsx.Root{Dir: ocellusDir}}
	arg, _ := json.Marshal(pic)
	res := callIn(t, context.Background(), "Read", `{"file_path":`+string(arg)+`}`, ws)
	if res.IsError || len(res.Media) != 1 || !strings.HasPrefix(res.Media[0].Path, filepath.Join(ocellusDir, layout.Media)+"/") || !strings.HasPrefix(res.Output, pic) {
		t.Fatalf("外面的图片冻结进工作空间目录: %+v", res)
	}
	rel, ok := tool.MediaSnapshot(ws, res.Media[0].Path)
	if !ok {
		t.Fatalf("快照的路径认得出: %s", res.Media[0].Path)
	}
	if err := os.WriteFile(pic, append(png, "changed"...), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := ws.Ocellus().ReadBytes(rel, fsx.MaxImage); err != nil || string(got) != string(png) {
		t.Fatalf("按 media 的路径读回读的时候的内容 = %q, %v", got, err)
	}
}

// 模型的文件工具不管路径在不在工作空间里 (容器里的写法与工作空间目录已经映射成根相对路径, 别的路径照系统的权限用):
// 工作空间外的绝对路径与 .. 出去的路径都能读, 写, 改, 查找, 结果里写成绝对路径; 工作空间里的写法不变.
func TestFileToolsReachPathsOutsideTheWorkspace(t *testing.T) {
	base := t.TempDir()
	work := filepath.Join(base, "work")
	other, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := fsx.New(work)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	outside := filepath.Join(other, "notes.txt")
	if err := os.WriteFile(outside, []byte("alpha\nneedle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }

	if res := call(t, ctx, "Read", `{"file_path":`+quote(outside)+`}`, root); res.IsError || !strings.Contains(res.Output, "needle") {
		t.Fatalf("读工作空间外的绝对路径: %+v", res)
	}
	rel, err := filepath.Rel(root.Dir, outside) // 工作空间目录是解开符号链接之后的 (macOS 的临时目录在 /private 下)
	if err != nil {
		t.Fatal(err)
	}
	if res := call(t, ctx, "Read", `{"file_path":`+quote(rel)+`}`, root); res.IsError || !strings.Contains(res.Output, "needle") {
		t.Fatalf("读 .. 出去的相对路径: %+v", res)
	}
	// 工作空间外的改动回执写绝对路径.
	if res := call(t, ctx, "Edit", `{"file_path":`+quote(outside)+`,"old_string":"alpha","new_string":"beta"}`, root); res.IsError {
		t.Fatalf("修改绝对路径: %+v", res)
	} else if !strings.Contains(res.Output, outside) {
		t.Fatalf("回执写绝对路径: %q", res.Output)
	}
	if b, _ := os.ReadFile(outside); string(b) != "beta\nneedle\n" {
		t.Fatalf("改写没落盘: %q", b)
	}
	fresh := filepath.Join(other, "deep", "new.txt")
	if res := call(t, ctx, "Write", `{"file_path":`+quote(fresh)+`,"content":"x\n"}`, root); res.IsError {
		t.Fatalf("在工作空间外新建 (含缺的父目录): %+v", res)
	}
	if b, _ := os.ReadFile(fresh); string(b) != "x\n" {
		t.Fatalf("新建没落盘: %q", b)
	}
	if res := call(t, ctx, "Glob", `{"pattern":"*.txt","path":`+quote(other)+`}`, root); res.IsError || !strings.Contains(res.Output, outside) || !strings.Contains(res.Output, fresh) {
		t.Fatalf("Glob 的结果写绝对路径: %+v", res)
	}
	if res := call(t, ctx, "Grep", `{"pattern":"needle","output_mode":"content","path":`+quote(other)+`}`, root); res.IsError || !strings.Contains(res.Output, outside+":2:") {
		t.Fatalf("Grep 的结果写绝对路径: %+v", res)
	}
	// 工作空间里的写法不变: 根相对, /workspace/..., 工作空间目录的绝对路径
	if err := os.WriteFile(filepath.Join(work, "in.txt"), []byte("inside\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"in.txt", filepath.Join(work, "in.txt")} {
		if res := call(t, ctx, "Read", `{"file_path":`+quote(p)+`}`, root); res.IsError || !strings.Contains(res.Output, "inside") {
			t.Fatalf("工作空间里的写法 %q: %+v", p, res)
		}
	}
	// 符号链接 (含绝对路径的目标) 先解开: 链接指到工作空间外面的, 与别处经链接进去的, 都按实际位置用
	if err := os.Symlink(other, filepath.Join(work, "ext")); err != nil {
		t.Fatal(err)
	}
	if res := call(t, ctx, "Read", `{"file_path":"ext/notes.txt"}`, root); res.IsError || !strings.Contains(res.Output, "needle") {
		t.Fatalf("工作空间里指到外面的链接: %+v", res)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	if res := call(t, ctx, "Write", `{"file_path":`+quote(filepath.Join(link, "viaLink.txt"))+`,"content":"y\n"}`, root); res.IsError {
		t.Fatalf("经绝对路径的链接新建: %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(other, "viaLink.txt")); string(b) != "y\n" {
		t.Fatalf("经链接新建没落到目标里: %q", b)
	}
}

// sandboxed 建一个运行时目录 home 与它下面的工作空间目录 (workspaces/7, 带 memory 的索引, 工作目录 work 是它的 files/),
// 一个额外选的工作目录 extra, 再按 mode 给出执行环境: docker 模式挂载 work 与 extra (docker socket 只要文件在, 构造不连 daemon).
func sandboxed(t *testing.T, mode sandbox.Mode) (ws testWS, home, work, extra string) {
	t.Helper()
	real := func() string {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		return dir
	}
	home, extra = real(), real()
	ocellusDir := filepath.Join(home, "workspaces", "7")
	work = filepath.Join(ocellusDir, "files")
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{filepath.Join(ocellusDir, "memory", "MEMORY.md"), filepath.Join(home, "memory", "MEMORY.md")} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("- [note](note.md)\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	sockDir, err := os.MkdirTemp("/tmp", "ocellusdk") // unix socket 的路径有长度上限, 测试的临时目录太深
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "d.sock")
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	box, err := sandbox.New(sandbox.Config{Mode: mode, Dir: work, ExtraDirs: []string{extra}, OcellusDir: ocellusDir, DockerSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	root, err := fsx.New(work)
	if err != nil {
		t.Fatal(err)
	}
	ocellusRoot, err := fsx.New(ocellusDir)
	if err != nil {
		t.Fatal(err)
	}
	return testWS{root: root, ocellus: ocellusRoot, box: box}, home, work, extra
}

// local 模式不设范围: 工作空间外的路径与指到外面的链接照系统权限读写.
func TestFileToolsInLocalModeReachAnywhere(t *testing.T) {
	ws, home, work, _ := sandboxed(t, sandbox.ModeLocal)
	ctx := context.Background()
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	outside, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(work, "out")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, input string }{
		{"Write", `{"file_path":"out/new.txt","content":"outside\n"}`},
		{"Read", `{"file_path":` + quote(filepath.Join(outside, "new.txt")) + `}`},
		{"Read", `{"file_path":` + quote(filepath.Join(home, "memory", "MEMORY.md")) + `}`},
	} {
		if res := callIn(t, ctx, c.name, c.input, ws); res.IsError {
			t.Errorf("%s %s 应照常: %+v", c.name, c.input, res)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(outside, "new.txt")); string(b) != "outside\n" {
		t.Fatalf("经链接写到外面 = %q", b)
	}
}

// Read, Grep 与 Glob 在工具输出的预算之内自己截, 结尾写明怎么接着读 (Read 的 offset, Grep 的翻页); 照着说的接着读能读到后面的内容.
func TestReadGrepAndGlobStayWithinTheOutputBudget(t *testing.T) {
	root, err := fsx.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bg := context.Background()
	var long strings.Builder
	for i := 1; i <= 500; i++ {
		fmt.Fprintf(&long, "needle %d %s\n", i, strings.Repeat("x", 60))
	}
	for i := 0; i < 30; i++ {
		if err := root.Write(fmt.Sprintf("dir/file-with-a-rather-long-name-%02d.txt", i), long.String()); err != nil {
			t.Fatal(err)
		}
	}
	const budget = 2000
	env := testEnv{ws: testWS{root: root}, session: 1, limit: budget}
	within := func(name string, res tool.Result) {
		t.Helper()
		if res.IsError || utf8.RuneCountInString(res.Output) > budget {
			t.Fatalf("%s 的结果超出预算 (%d 个字符): %v\n%s", name, utf8.RuneCountInString(res.Output), res.IsError, res.Output)
		}
	}

	res := callEnv(t, bg, "Read", `{"file_path":"dir/file-with-a-rather-long-name-00.txt"}`, env)
	within("Read", res)
	m := regexp.MustCompile(`\(Showing lines 1-(\d+) of 501\. Read on with offset (\d+)\.\)\n$`).FindStringSubmatch(res.Output)
	if m == nil {
		t.Fatalf("Read 没写明从哪一行接着读:\n%s", res.Output)
	}
	if next := callEnv(t, bg, "Read", `{"file_path":"dir/file-with-a-rather-long-name-00.txt","offset":`+m[2]+`}`, env); !strings.HasPrefix(next.Output, m[2]+"\tneedle "+m[2]+" ") {
		t.Fatalf("从 offset %s 接着读应从这一行开始:\n%.200s", m[2], next.Output)
	}

	res = callEnv(t, bg, "Grep", `{"pattern":"needle","output_mode":"content","head_limit":0}`, env)
	within("Grep", res)
	m = regexp.MustCompile(`\[Showing results with pagination = limit: (\d+)\]$`).FindStringSubmatch(res.Output)
	if m == nil {
		t.Fatalf("Grep 没写明怎么接着翻:\n%s", res.Output)
	}
	if next := callEnv(t, bg, "Grep", `{"pattern":"needle","output_mode":"content","head_limit":0,"offset":`+m[1]+`}`, env); !strings.Contains(next.Output, "offset: "+m[1]) {
		t.Fatalf("Grep 接着翻的一页应写明 offset:\n%s", next.Output)
	}

	res = callEnv(t, bg, "Glob", `{"pattern":"**/*.txt"}`, env)
	within("Glob", res)
	if !strings.HasSuffix(res.Output, "(Results are truncated. Consider using a more specific path or pattern.)") {
		t.Fatalf("Glob 截掉的要写明:\n%s", res.Output)
	}
}
