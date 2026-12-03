package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/fsx"
)

// inProcess 是在本进程里执行的 Call: 请求与回答照样过一遍 JSON 与 Serve, 同容器里的小程序收发的是同样的字节.
func inProcess(ctx context.Context, req Request) (Response, error) {
	in, err := json.Marshal(req)
	if err != nil {
		return Response{}, err
	}
	var out bytes.Buffer
	if err := Serve(ctx, bytes.NewReader(in), &out); err != nil {
		return Response{}, err
	}
	var res Response
	return res, json.Unmarshal(out.Bytes(), &res)
}

func newDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// 经 remote 的每种操作与直接用 fsx 的结果一样: 定位, 读, 写, 改写, 列目录, 找文件, 搜内容, 建, 移, 删.
func TestOperationsMatchTheLocalFileSystem(t *testing.T) {
	ctx := context.Background()
	dir := newDir(t, map[string]string{"a.txt": "one\ntwo\n", "src/b.go": "package b\n"})
	var root fsx.FS = New(inProcess, dir)
	at, err := root.Reach("a.txt")
	if err != nil || at.Dir != dir || at.Rel != "a.txt" || at.Label != "a.txt" || at.Path() != dir+"/a.txt" {
		t.Fatalf("Reach = %+v, %v", at, err)
	}
	local, err := fsx.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	wantText, wantSum, _ := local.Read("a.txt", 0, 0, 1000)
	text, sum, err := at.Root.Read(at.Rel, 0, 0, 1000)
	if err != nil || text != wantText || sum != wantSum || sum != fsx.SumOf([]byte("one\ntwo\n")) {
		t.Fatalf("Read = %q %x %v, want %q %x", text, sum, err, wantText, wantSum)
	}
	if err := root.Rewrite("a.txt", false, func(old []byte, existed bool) ([]byte, error) {
		if string(old) != "one\ntwo\n" || !existed {
			t.Fatalf("Rewrite gave %q %v", old, existed)
		}
		return []byte("three\n"), nil
	}); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "three\n" {
		t.Fatalf("after Rewrite: %q", got)
	}
	if err := root.Rewrite("new/c.txt", true, func(old []byte, existed bool) ([]byte, error) {
		if existed {
			t.Fatal("new file existed")
		}
		return []byte("c"), nil
	}); err != nil {
		t.Fatal(err)
	}
	items, err := root.List("")
	if err != nil || len(items) != 3 || items[0].Name != "new" || items[1].Name != "src" || items[2].Name != "a.txt" {
		t.Fatalf("List = %+v, %v", items, err)
	}
	files, _, err := root.Glob(ctx, "*.go", "", true)
	if err != nil || len(files) != 1 || files[0].Path != "src/b.go" {
		t.Fatalf("Glob = %+v, %v", files, err)
	}
	hits, _, err := root.Grep(ctx, fsx.GrepOptions{Pattern: "package", Lines: true})
	if err != nil || len(hits) != 1 || hits[0].Path != "src/b.go" || len(hits[0].Lines) != 1 {
		t.Fatalf("Grep = %+v, %v", hits, err)
	}
	found, err := root.Find(ctx, "b.go", 10, true)
	if err != nil || len(found) != 1 || found[0].Path != "src/b.go" {
		t.Fatalf("Find = %+v, %v", found, err)
	}
	if err := root.Mkdir("d"); err != nil {
		t.Fatal(err)
	}
	if err := root.Move("new/c.txt", "d/c.txt"); err != nil {
		t.Fatal(err)
	}
	if data, err := root.ReadBytes("d/c.txt", 10); err != nil || string(data) != "c" {
		t.Fatalf("ReadBytes = %q, %v", data, err)
	}
	if err := root.Delete("d"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "d")); !os.IsNotExist(err) {
		t.Fatalf("d should be gone: %v", err)
	}
}

// 错误跨过去之后仍认得出类别 (errors.Is), 文案是原话.
func TestErrorsKeepTheirKind(t *testing.T) {
	dir := newDir(t, map[string]string{"a.txt": "a"})
	root := New(inProcess, dir)
	if _, _, err := root.ReadAll("missing.txt"); !fsx.IsNotExist(err) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file: %v", err)
	}
	if err := root.Create("a.txt"); !errors.Is(err, fsx.ErrExist) {
		t.Fatalf("existing name: %v", err)
	}
	if _, _, err := root.ReadAll(""); !errors.Is(err, fsx.ErrInvalid) {
		t.Fatalf("reading a directory: %v", err)
	}
}

// 改写的两步之间文件被别处改了: 不写, 报 ErrChanged.
func TestRewriteRefusesAFileChangedInBetween(t *testing.T) {
	dir := newDir(t, map[string]string{"a.txt": "a"})
	root := New(inProcess, dir)
	err := root.Rewrite("a.txt", false, func([]byte, bool) ([]byte, error) {
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("someone else"), 0o644); err != nil {
			t.Fatal(err)
		}
		return []byte("mine"), nil
	})
	if !errors.Is(err, fsx.ErrChanged) {
		t.Fatalf("Rewrite = %v, want ErrChanged", err)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(got) != "someone else" {
		t.Fatalf("the other write was overwritten: %q", got)
	}
}
