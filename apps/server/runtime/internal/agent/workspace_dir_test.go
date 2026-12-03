package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/agent/store"
	"github.com/ccobcode/ocellus/runtime/internal/editor"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 目录保留测试没有启动容器: 用隔离接口表达容器不存在, 不依赖或删除开发机的同名容器.
func absentContainers(t *testing.T, db *sql.DB) {
	t.Helper()
	dir, err := os.MkdirTemp("", "ocellus-docker-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, "d.sock"))
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: http.NotFoundHandler()}
	go server.Serve(listener)
	t.Cleanup(func() { server.Close() })
	st, err := store.Open(context.Background(), db)
	if err != nil {
		t.Fatal(err)
	}
	settings := DefaultSettings()
	settings.Sandbox.DockerSocket = listener.Addr().String()
	raw, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSettings(context.Background(), raw); err != nil {
		t.Fatal(err)
	}
}

// userDir 在临时目录里造一个用户自己的目录 (里面有文件), 当作新建工作空间时选的目录; 不碰用户真实的目录.
func userDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// canonical 是路径解开符号链接之后的样子 (macOS 上临时目录在 /private 下).
func canonical(path string) string {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(p)
	}
	return filepath.Clean(path)
}

// intact 报告用户目录与里面的文件都原样在.
func intact(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, "keep.txt"))
	return err == nil && string(b) == "mine"
}

// 选作工作目录的路径: 校验只认系统能定的 (存在, 是目录, 进程能读写进入) 与不和运行时目录重叠 (它本身, 它里面的, 包着它的),
// 拒绝的原因写进错误, 合规的返回解开符号链接之后的路径; 别的目录 (根, 整个主目录), 与别的工作空间的目录是否相同或相套, 都不另设限制.
func TestWorkspaceDirectoriesAreOnlyHeldToWhatTheSystemDecides(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "ocellus-home")
	fakeHome := filepath.Join(tmp, "someone")
	for _, d := range []string{home, fakeHome, filepath.Join(home, "workspaces", "3"), filepath.Join(tmp, "taken", "inner"), filepath.Join(tmp, "locked")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", fakeHome)
	file := filepath.Join(tmp, "a-file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(tmp, "taken"), filepath.Join(tmp, "taken-link")); err != nil {
		t.Fatal(err)
	}
	ws := &workspace.Provider{Root: filepath.Join(home, "workspaces")}
	m := &Module{Workspaces: ws, Editor: &editor.Module{Workspaces: ws}}
	m.Workspaces.External.SetWorkspace(5, canonical(filepath.Join(tmp, "taken")))

	cases := map[string]string{
		"":                                     "no path given",
		"relative/dir":                         "write an absolute path",
		filepath.Join(tmp, "missing"):          "does not exist",
		file:                                   "not a directory",
		home:                                   "overlaps the runtime directory",
		filepath.Join(home, "workspaces", "3"): "overlaps the runtime directory",
		tmp:                                    "overlaps the runtime directory",
	}
	for path, want := range cases {
		_, err := m.Editor.CheckDir(path)
		if !errors.Is(err, workspace.ErrInvalidDirectory) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: 要以 %q 拒绝, 得到 %v", path, want, err)
		}
	}
	if os.Geteuid() != 0 {
		locked := filepath.Join(tmp, "locked")
		if err := os.Chmod(locked, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
		if _, err := m.Editor.CheckDir(locked); err == nil || !strings.Contains(err.Error(), "cannot read and write") {
			t.Errorf("没有写权限的目录要拒绝: %v", err)
		}
	}
	// 不设限制的: 整个主目录 (不包着运行时目录时), 别的工作空间选过的目录 (相同, 链接过去的, 里面的)
	for _, free := range []string{
		fakeHome, filepath.Join(tmp, "taken"), filepath.Join(tmp, "taken-link"), filepath.Join(tmp, "taken", "inner"),
	} {
		if got, err := m.Editor.CheckDir(free); err != nil || got != canonical(free) {
			t.Errorf("%s 不设限制, 能选: %q %v", free, got, err)
		}
	}
	if _, err := m.Editor.CheckDir("/"); err != nil && strings.Contains(err.Error(), "根目录") {
		t.Errorf("根目录不另设限制, 能不能读写由系统定: %v", err)
	}
	ok := filepath.Join(fakeHome, "projects", "site")
	if err := os.MkdirAll(ok, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(ok, filepath.Join(tmp, "site-link")); err != nil {
		t.Fatal(err)
	}
	got, err := m.Editor.CheckDir(filepath.Join(tmp, "site-link"))
	if err != nil || got != canonical(ok) {
		t.Fatalf("返回解开链接的路径: %q %v", got, err)
	}
	if got, err := m.Editor.CheckDir("~/projects/site"); err != nil || got != canonical(ok) {
		t.Fatalf("~ 展开成用户主目录: %q %v", got, err)
	}
}

// 工作空间的目录新建时选, 之后也能加目录, 换顺序 (第一个是默认的); 运行时目录下的那个也能列进去; 系统工作空间不能改;
// 选的目录随库重启后还在.
func TestWorkspaceDirectoriesCanBeAddedAndReordered(t *testing.T) {
	db := openTestDB(t)
	home := t.TempDir()
	m := newModule(t, db, home, nil)
	ctx := context.Background()
	dir, other := userDir(t, "site"), userDir(t, "blog")

	if _, err := m.Editor.SetDirs(ctx, 7, []string{dir, filepath.Join(other, "missing")}); !errors.Is(err, workspace.ErrInvalidDirectory) {
		t.Fatalf("invalid secondary path: %v", err)
	}
	got, err := m.Editor.SetDirs(ctx, 7, []string{dir, other, dir})
	if err != nil || !slices.Equal(got, []string{canonical(dir), canonical(other)}) {
		t.Fatalf("选目录: %v %v", got, err)
	}
	want := []string{canonical(other), canonical(dir)}
	if got, err := m.Editor.SetDirs(ctx, 7, []string{other, dir}); err != nil || !slices.Equal(got, want) {
		t.Fatalf("换顺序之后第一个是默认的: %v %v", got, err)
	}
	addDir(t, m, 9)
	managed := m.Workspaces.ManagedDir(9)
	if got, err := m.Editor.SetDirs(ctx, 9, []string{managed, other}); err != nil || got[0] != managed || len(got) != 2 {
		t.Fatalf("在用运行时目录下的那个时加一个目录: %v %v", got, err)
	}
	if got, err := m.Editor.SetDirs(ctx, 10, []string{dir}); err != nil || got[0] != canonical(dir) {
		t.Fatalf("两个工作空间可以选同一个目录: %v %v", got, err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}

	m2 := newModule(t, db, home, nil)
	defer m2.Close(ctx)
	if paths, chosen, _ := m2.Editor.Directory(7); !slices.Equal(paths, want) || !chosen {
		t.Fatalf("重启后选的目录还在: %v %v", paths, chosen)
	}
	if paths, chosen, _ := m2.Editor.Directory(8); paths[0] != m2.Workspaces.ManagedDir(8) || chosen {
		t.Fatalf("没选的用运行时目录下的: %v %v", paths, chosen)
	}
}

// 选的目录被用户挪走或删掉时, 读到的目录 exists 为 false (控制台据此提示), 关联照旧记着; 挪回来又是 true.
func TestAMovedChosenDirectoryReadsAsMissing(t *testing.T) {
	db := openTestDB(t)
	m := newModule(t, db, t.TempDir(), nil)
	ctx := context.Background()
	defer m.Close(ctx)
	dir := userDir(t, "site")
	if _, err := m.Editor.SetDirs(ctx, 7, []string{dir}); err != nil {
		t.Fatal(err)
	}
	if _, chosen, exists := m.Editor.Directory(7); !chosen || !exists {
		t.Fatalf("选的目录在: %v %v", chosen, exists)
	}
	want, moved := canonical(dir), dir+"-moved"
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	if paths, chosen, exists := m.Editor.Directory(7); !chosen || exists || paths[0] != want {
		t.Fatalf("挪走之后读作不在, 路径照旧: %v %v %v", paths, chosen, exists)
	}
	if err := os.Rename(moved, dir); err != nil {
		t.Fatal(err)
	}
	if _, _, exists := m.Editor.Directory(7); !exists {
		t.Fatal("挪回来又在")
	}
}

// 删除工作空间: 会话照常清掉, 选的目录与里面的文件原样留着, 不进回收站; 只删记着它的那一行.
func TestDeletingAWorkspaceKeepsItsChosenDirectory(t *testing.T) {
	db := openTestDB(t)
	absentContainers(t, db)
	home := t.TempDir()
	m := newModule(t, db, home, nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	dir := userDir(t, "site")
	if _, err := m.Editor.SetDirs(ctx, 7, []string{dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Workspaces.Files(ctx, 7, true); err != nil { // 用过: 建出工作空间目录
		t.Fatal(err)
	}
	addSession(t, m, 7)

	m.WorkspaceDeleted(7)
	waitUntil(t, "工作空间 7 的会话清掉了, 选的目录解除关联", func() bool {
		c, _, _ := m.Store.WorkspaceConfig(ctx, 7)
		return sessionsOf(m, 7) == 0 && len(c.Dirs) == 0
	})
	if !intact(dir) {
		t.Fatal("选的目录与里面的文件要原样留着")
	}
	if _, ok := m.Workspaces.External.Get(7); ok {
		t.Fatal("内存里的关联也要去掉")
	}
	if found, _ := filepath.Glob(filepath.Join(home, "trash", "*", "*", "*", "keep.txt")); len(found) != 0 {
		t.Fatalf("选的目录不进回收站: %v", found)
	}
}

// 启动矫正: 库里已经没有这个工作空间, 选的目录照样只解除关联, 不挪; 换了库 (库里没有关联) 时只认运行时目录下的, 选的目录同样不碰.
func TestStartupNeverMovesAChosenDirectory(t *testing.T) {
	db := openTestDB(t)
	absentContainers(t, db)
	home := t.TempDir()
	ctx := context.Background()
	m1 := newModule(t, db, home, nil)
	gone8, other := userDir(t, "site"), userDir(t, "blog")
	if _, err := m1.Editor.SetDirs(ctx, 8, []string{gone8}); err != nil { // 工作空间 8 已删
		t.Fatal(err)
	}
	if _, err := m1.Editor.SetDirs(ctx, 9, []string{other}); err != nil { // 9 还在, 但换了库之后库里没有它的关联
		t.Fatal(err)
	}
	addSession(t, m1, 7)
	addSession(t, m1, 8)
	if err := m1.Close(ctx); err != nil {
		t.Fatal(err)
	}

	exists := func(_ context.Context, id int64) (bool, error) { return id == 7 || id == 9, nil }
	m2 := newModule(t, db, home, exists)
	waitUntil(t, "已删的工作空间 8 清掉了", func() bool {
		c, _, _ := m2.Store.WorkspaceConfig(ctx, 8)
		return sessionsOf(m2, 8) == 0 && len(c.Dirs) == 0
	})
	if !intact(gone8) || !intact(other) {
		t.Fatal("选的目录一个都不能挪")
	}
	if err := m2.Close(ctx); err != nil {
		t.Fatal(err)
	}

	if _, err := db.Exec(`DELETE FROM agent_workspaces`); err != nil { // 换了库: 库里没有任何关联
		t.Fatal(err)
	}
	m3 := newModule(t, db, home, func(_ context.Context, id int64) (bool, error) { return id == 7, nil })
	defer m3.Close(ctx)
	waitUntil(t, "矫正跑完 (工作空间 7 还在)", func() bool { return sessionsOf(m3, 7) == 1 })
	if !intact(gone8) || !intact(other) {
		t.Fatal("库里没有关联时, 运行时目录以外的目录照样不碰")
	}
}

// 删除工作空间时先拆沙箱, 拆不干净 (运行时目录下的目录处置不了) 就留着这个工作空间的配置那一行, 下次清理再来; 拆干净了才删.
func TestForgetKeepsTheConfigWhenTheSandboxIsNotRemoved(t *testing.T) {
	db := openTestDB(t)
	absentContainers(t, db)
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(context.Background())
	ctx := context.Background()
	env := "A=1"
	if err := m.Editor.SaveEnv(ctx, 7, &env); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Workspaces.Files(ctx, 7, true); err != nil { // 用过: 建出运行时目录下的目录
		t.Fatal(err)
	}
	if err := m.Editor.Forget(ctx, 7, func(string) error { return errors.New("busy") }); err == nil {
		t.Fatal("discard failed: Forget reports it")
	}
	if c, ok, err := m.Store.WorkspaceConfig(ctx, 7); err != nil || !ok || c.Env == nil || *c.Env != env {
		t.Fatalf("the row stays: %+v %v %v", c, ok, err)
	}
	if err := m.Editor.Forget(ctx, 7, func(string) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.Store.WorkspaceConfig(ctx, 7); err != nil || ok {
		t.Fatalf("the row is deleted: %v %v", ok, err)
	}
}
