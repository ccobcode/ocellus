package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

func TestInitializeWorkspaceDirectoryUsesTheWorkspaceProvider(t *testing.T) {
	primary, secondary := t.TempDir(), t.TempDir()
	p := &workspace.Provider{Root: t.TempDir()}
	p.External.SetWorkspace(2, primary, secondary)
	h := &Handler{LookupWorkspace: workspaces(1, 2), Workspace: p}
	for _, id := range []int{1, 2, 1, 2} {
		w := do(h, "POST", fmt.Sprintf("/workspaces/%d/directory", id), "")
		if w.Code != http.StatusOK {
			t.Fatalf("initialize %d: %d %s", id, w.Code, w.Body.String())
		}
	}
	for _, id := range []int64{1, 2} {
		if _, err := os.Stat(filepath.Join(p.OcellusDir(id), "memory")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := os.Stat(p.Dir(1)); err != nil {
		t.Fatalf("the managed working directory should exist: %v", err)
	}
	for _, dir := range []string{primary, secondary} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("chosen directories should stay unchanged: %v %v", entries, err)
		}
	}
	if w := do(h, "POST", "/workspaces/404/directory", ""); w.Code != http.StatusNotFound {
		t.Fatalf("unknown workspace: %d %s", w.Code, w.Body.String())
	}
	if _, err := os.Stat(p.OcellusDir(404)); !os.IsNotExist(err) {
		t.Fatalf("unknown workspace was initialized: %v", err)
	}
}

// 工作空间的目录: 读实际用的目录与它在不在; 定目录不合规 400, 有人在干活 409, 不存在的工作空间 404; 校验接口只校验不改.
func TestWorkspaceDirectoryRoutes(t *testing.T) {
	chosen := map[int64][]string{}
	gone := map[int64]bool{}
	busy := map[int64]bool{}
	h := &Handler{
		LookupWorkspace: workspaces(1, 2),
		WorkspaceDirectory: func(id int64) ([]string, bool, bool) {
			if dir, ok := chosen[id]; ok {
				return dir, true, !gone[id]
			}
			return []string{fmt.Sprintf("/home/ocellus/.ocellus/workspaces/%d", id)}, false, false
		},
		Workspace: &workspace.Provider{Root: "/home/ocellus/.ocellus/workspaces"},
		SetWorkspaceDirectory: func(_ context.Context, id int64, paths []string) ([]string, error) {
			switch {
			case busy[id]:
				return nil, workspace.ErrWorkspaceBusy
			case !strings.HasPrefix(paths[0], "/"):
				return nil, fmt.Errorf("%w: 目录要写绝对路径", workspace.ErrInvalidDirectory)
			}
			chosen[id] = paths
			return paths, nil
		},
		CheckDirectory: func(path string) (string, error) {
			if !strings.HasPrefix(path, "/") {
				return "", fmt.Errorf("%w: 目录要写绝对路径", workspace.ErrInvalidDirectory)
			}
			return path, nil
		},
	}
	if w := do(h, "POST", "/directories/check", `{"paths":["/site","relative"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("validate secondary directory: %d %s", w.Code, w.Body.String())
	}

	if w := do(h, "GET", "/workspaces/1/directory", ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"chosen":false`) {
		t.Fatalf("没选目录: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PUT", "/workspaces/1/directory", `{"paths":["relative"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("不合规 400: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PUT", "/workspaces/1/directory", `{"paths":["/Users/someone/site"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"chosen":true`) {
		t.Fatalf("选目录: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PUT", "/workspaces/1/directory", `{"paths":["/Users/someone/blog","/Users/someone/site"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"path":"/Users/someone/blog"`) {
		t.Fatalf("加目录, 换默认的: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "GET", "/workspaces/1/directory", ""); !strings.Contains(w.Body.String(), `"paths":["/Users/someone/blog","/Users/someone/site"]`) || !strings.Contains(w.Body.String(), `"exists":true`) {
		t.Fatalf("读到选的目录, 它们在: %s", w.Body.String())
	}
	busy[1] = true
	if w := do(h, "PUT", "/workspaces/1/directory", `{"paths":["/Users/someone/site"]}`); w.Code != http.StatusConflict {
		t.Fatalf("有人在干活 409: %d %s", w.Code, w.Body.String())
	}
	busy[1] = false
	gone[1] = true
	if w := do(h, "GET", "/workspaces/1/directory", ""); !strings.Contains(w.Body.String(), `"chosen":true`) || !strings.Contains(w.Body.String(), `"exists":false`) {
		t.Fatalf("选的目录被挪走后 exists 为 false: %s", w.Body.String())
	}
	if w := do(h, "PUT", "/workspaces/5/directory", `{"paths":["/Users/someone/x"]}`); w.Code != http.StatusNotFound {
		t.Fatalf("不存在的工作空间 404: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/directories/check", `{"paths":["/Users/someone/y"]}`); w.Code != http.StatusOK || chosen[2] != nil {
		t.Fatalf("校验只校验不改: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "POST", "/directories/check", `{"paths":["y"]}`); w.Code != http.StatusBadRequest {
		t.Fatalf("校验不合规 400: %d %s", w.Code, w.Body.String())
	}
	if w := do(h, "PUT", "/workspaces/2/directory", `{"paths":["/site","/shared"]}`); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"path":"/site","paths":["/site","/shared"]`) {
		t.Fatalf("ordered directory selection: %d %s", w.Code, w.Body.String())
	}
}

// 网页里选目录: 手写的路径怎么写都认. 以分隔符结尾 (或不写, 即主目录) 列它的子目录; 不以分隔符结尾列上一级里以最后一段开头的 (不分大小写, 像按 Tab).
// 不含文件, 指向目录的符号链接算, 按名字排; 点开头的要 hidden 才列 (写的最后一段以点开头时也列); ~ 展开成用户主目录;
// Target 是写的路径本身, Usable 与 Reason 说它此刻能不能选 (同校验); 要列的目录不存在, 不是目录, 读不了都 400.
func TestListDirectories(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"beta", "Alpha", ".hidden", "locked"} {
		if err := os.Mkdir(filepath.Join(root, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "notes.txt")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "beta"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(file, filepath.Join(root, "filelink")); err != nil {
		t.Fatal(err)
	}
	h := &Handler{CheckDirectory: func(path string) (string, error) {
		if path == root {
			return "", fmt.Errorf("%w: 示范的拒绝原因", workspace.ErrInvalidDirectory)
		}
		if info, err := os.Stat(path); err != nil || !info.IsDir() {
			return "", fmt.Errorf("%w: 不存在或不是目录: %s", workspace.ErrInvalidDirectory, path)
		}
		return path, nil
	}}
	list := func(path string, query ...string) (int, directoryListing, string) {
		target := "/directories?path=" + url.QueryEscape(path)
		for _, q := range query {
			target += "&" + q
		}
		w := do(h, "GET", target, "")
		var body struct {
			Data directoryListing `json:"data"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return w.Code, body.Data, w.Body.String()
	}
	names := func(l directoryListing) string {
		var out []string
		for _, d := range l.Dirs {
			out = append(out, d.Name)
			if d.Path != filepath.Join(l.Path, d.Name) {
				t.Errorf("%s 的路径: %s", d.Name, d.Path)
			}
		}
		return strings.Join(out, ",")
	}
	sep := string(filepath.Separator)

	t.Setenv("HOME", root)
	code, got, raw := list("")
	if code != http.StatusOK || got.Path != root || got.Target != root || got.Parent != filepath.Dir(root) || names(got) != "Alpha,beta,link,locked" {
		t.Fatalf("不给路径是主目录: %d %s", code, raw)
	}
	if got.Usable || got.Reason != "示范的拒绝原因" {
		t.Fatalf("目标不能选, 写明原因: %s", raw)
	}
	if _, got, raw = list("~" + sep); got.Path != root || names(got) != "Alpha,beta,link,locked" {
		t.Fatalf("~ 展开成主目录: %s", raw)
	}
	if _, got, raw = list(filepath.Join(root, "beta") + sep); got.Path != filepath.Join(root, "beta") || !got.Usable || !strings.Contains(raw, `"dirs":[]`) {
		t.Fatalf("以分隔符结尾是进到它里面; 没有子目录的目录能选: %s", raw)
	}
	if _, got, raw = list(filepath.Join(root, "beta")); got.Path != root || got.Prefix != "beta" || names(got) != "beta" || got.Target != filepath.Join(root, "beta") || !got.Usable {
		t.Fatalf("不以分隔符结尾是列上一级里以它开头的, 目标是它自己: %s", raw)
	}
	if _, got, raw = list(root + sep + "BE"); got.Path != root || got.Prefix != "BE" || names(got) != "beta" || got.Usable {
		t.Fatalf("前缀不分大小写; 没写完的名字不是目录, 不能选: %s", raw)
	}
	if _, got, raw = list(root + sep + "zzz"); names(got) != "" || got.Usable || !strings.Contains(raw, `"dirs":[]`) {
		t.Fatalf("没有匹配的也是 200, 列表空: %s", raw)
	}
	if _, got, raw = list(root + sep); strings.Contains(names(got), ".hidden") {
		t.Fatalf("点开头的默认不列: %s", raw)
	}
	if _, got, raw = list(root+sep, "hidden=1"); names(got) != ".hidden,Alpha,beta,link,locked" {
		t.Fatalf("hidden=1 列点开头的: %s", raw)
	}
	if _, got, raw = list(root + sep + ".h"); names(got) != ".hidden" {
		t.Fatalf("写的最后一段以点开头时列点开头的: %s", raw)
	}
	// 原因带控制台词表里的 key 与插值用的值
	w := do(h, "GET", "/directories?path="+url.QueryEscape(filepath.Join(root, "absent")+sep), "")
	var env struct {
		Key  string         `json:"key"`
		Args map[string]any `json:"args"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &env)
	if w.Code != http.StatusBadRequest || env.Key != "directory.missing" || env.Args["path"] != filepath.Join(root, "absent") {
		t.Fatalf("不存在的目录 400 带 key: %d %s", w.Code, w.Body.String())
	}
	if got, err := listDirectory("/", false); err != nil || got.Parent != "" || got.Path != "/" {
		t.Fatalf("根目录没有上一级: %+v %v", got, err)
	}
	for path, want := range map[string]string{
		"relative":                              `"key":"directory.relative"`,
		filepath.Join(root, "absent") + sep:     `"key":"directory.missing"`,
		filepath.Join(root, "absent", "deeper"): `"key":"directory.missing"`,
		file + sep:                              `"key":"directory.notDir"`,
	} {
		if code, _, raw := list(path); code != http.StatusBadRequest || !strings.Contains(raw, want) {
			t.Errorf("%s: 要 400 %s, 得 %d %s", path, want, code, raw)
		}
	}
	if os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		if err := os.Chmod(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if code, _, raw := list(locked + sep); code != http.StatusBadRequest || !strings.Contains(raw, "directory.unreadable") || !strings.Contains(raw, "permission denied") {
			t.Errorf("读不了的目录 400: %d %s", code, raw)
		}
	}
}
