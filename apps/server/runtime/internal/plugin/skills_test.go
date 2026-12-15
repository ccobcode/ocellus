package plugin

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeSkilled 在 dir 写一个声明了 skills 的插件: skills/hello 里有 SKILL.md (正文 body), 可执行的 run.sh,
// 指到 skills/ 外面 (插件根里) 的符号链接 ref.md, 与指到插件目录外的符号链接 host.md. 返回 dir.
func writeSkilled(t *testing.T, dir, id, body string) string {
	t.Helper()
	writeUnit(t, dir, id, `{}`)
	files := map[string]string{
		"plugin.json":              fmt.Sprintf(`{"id":"%s","name":"%s","version":"1","entry":"index.js","protocol":%d,"skills":"skills"}`, id, id, Protocol),
		"shared.md":                "shared reference",
		"skills/hello/SKILL.md":    "---\nname: hello\ndescription: Say hello.\n---\n" + body,
		"skills/hello/run.sh":      "#!/bin/sh\necho hi\n",
		"skills/hello/sub/note.md": "nested",
	}
	for name, text := range files {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(filepath.Join(dir, "skills/hello/run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../shared.md", filepath.Join(dir, "skills/hello/ref.md")); err != nil {
		t.Fatal(err)
	}
	host := filepath.Join(t.TempDir(), "host.md")
	if err := os.WriteFile(host, []byte("host secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(host, filepath.Join(dir, "skills/hello/host.md")); err != nil {
		t.Fatal(err)
	}
	return dir
}

// 插件的 Skill 从运行时目录里的暂存装载, 不论插件根在哪 (内置插件的插件根在 Docker 共享不到的桌面应用里): 插件根的 skills/ 整份拷到
// <暂存目录>/<id>/skills/, Skill 的目录指向这份; 脚本留着执行位, 指到 skills/ 外面的链接拷成它指向的内容. 启动后删掉别的条目
// (已不在的插件的暂存, 上次没走完的临时目录); 重载换上新的一份, 停用删掉它的暂存.
func TestPluginSkillsLoadFromTheirStagedCopy(t *testing.T) {
	root := t.TempDir()
	stage := filepath.Join(root, SkillsDir)
	for _, leftover := range []string{"gone/skills/old", stagingPrefix + "demo-123/skills"} {
		if err := os.MkdirAll(filepath.Join(stage, leftover), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dir := writeSkilled(t, filepath.Join(root, "bundle", "demo"), "demo", "Run run.sh.")
	h, _ := startManager(t, ManagerConfig{Mounted: []string{dir}, SkillsRoot: stage})

	s, ok := h.catalog.Skill("demo:hello")
	if !ok {
		t.Fatal("插件的 Skill 没装上")
	}
	staged := filepath.Join(stage, "demo", "skills", "hello")
	if s.Dir != staged {
		t.Fatalf("Skill 的目录是暂存的那份: got %s, want %s", s.Dir, staged)
	}
	if info, err := os.Stat(filepath.Join(staged, "run.sh")); err != nil || info.Mode().Perm()&0o100 == 0 {
		t.Fatalf("脚本留着执行位: %v %v", info, err)
	}
	if info, err := os.Lstat(filepath.Join(staged, "ref.md")); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("链接拷成它指向的内容: %v %v", info, err)
	}
	if got, _ := os.ReadFile(filepath.Join(staged, "ref.md")); string(got) != "shared reference" {
		t.Fatalf("链接的内容: %q", got)
	}
	if got, _ := os.ReadFile(filepath.Join(staged, "sub", "note.md")); string(got) != "nested" {
		t.Fatalf("子目录照拷: %q", got)
	}
	if _, err := os.Lstat(filepath.Join(staged, "host.md")); !os.IsNotExist(err) {
		t.Fatalf("指到插件目录外的链接不拷进暂存 (它只读挂进沙箱): %v", err)
	}
	entries, err := os.ReadDir(stage)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "demo" {
		t.Fatalf("启动后暂存目录里只有加载着的插件: %v", entries)
	}

	if err := os.Remove(filepath.Join(dir, "skills/hello/run.sh")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skills/hello/SKILL.md"), []byte("---\nname: hello\ndescription: Say hello.\n---\nNew body."), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := post(h, http.MethodPost, "/plugins/demo/reload"); w.Code != http.StatusOK {
		t.Fatalf("重载: %d %s", w.Code, w.Body)
	}
	if s, _ := h.catalog.Skill("demo:hello"); !strings.Contains(s.Body, "New body.") {
		t.Fatalf("重载后是新的正文: %q", s.Body)
	}
	if _, err := os.Stat(filepath.Join(staged, "run.sh")); !os.IsNotExist(err) {
		t.Fatalf("重载换上整份新的, 删了的文件不留: %v", err)
	}

	if w := post(h, http.MethodPost, "/plugins/demo/disable"); w.Code != http.StatusOK {
		t.Fatalf("停用: %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(filepath.Join(stage, "demo")); !os.IsNotExist(err) {
		t.Fatalf("停用后删掉它的暂存: %v", err)
	}
}

// 没有暂存目录的插件宿主加载不了声明了 skills 的插件, 报错写明原因.
func TestPluginSkillsNeedAStagingDirectory(t *testing.T) {
	dir := writeSkilled(t, t.TempDir(), "demo", "Body.")
	if p, err := NewManager(ManagerConfig{}).load(context.Background(), dir); err == nil || !strings.Contains(err.Error(), "no directory to stage plugin skills") {
		if p != nil {
			p.Close()
		}
		t.Fatalf("没有暂存目录: %v", err)
	}
}
