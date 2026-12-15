package sandbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

func TestAbsoluteDirectoriesDocker(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(root, "first"), filepath.Join(root, "other project")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte(filepath.Base(dir)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	box, err := New(Config{Mode: ModeDocker, Dir: first, ExtraDirs: []string{second}, Name: fmt.Sprintf("ocellus-path-test-%d", os.Getpid()), Image: "ocellus-sandbox:latest", DockerSocket: testSocket()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = box.Remove(context.Background()) })
	var out strings.Builder
	result := box.Run(context.Background(), Exec{Command: "printf '%s\\n' \"$PWD\"; cat note.txt; printf '\\n'; cat " + shellQuote(filepath.Join(second, "note.txt")), Out: &out})
	if result.Err != nil || result.ExitCode != 0 || out.String() != first+"\nfirst\nother project" {
		t.Fatalf("result=%+v output=%q", result, out.String())
	}
	info, err := box.api.inspect(context.Background(), box.cfg.Name)
	if err != nil || !containerMatches(info, box.cfg, info.Image) {
		t.Fatalf("container did not retain mapping: %v", err)
	}
}

// 工作空间目录 (运行时目录下的, 或新建时选的本机目录) 按绝对路径原位挂载到容器, 工作目录是第一个目录;
// 已有容器的工作目录或挂载对不上时不复用 (重建).
func TestDockerMountsWorkspaceDirectoriesAtTheirAbsolutePaths(t *testing.T) {
	cfg := Config{Dir: "/host/site", ExtraDirs: []string{"/host/site/shared", "/host/other:project"}}
	config, host := createBody(cfg)
	want := []mount.Mount{
		{Type: mount.TypeBind, Source: "/host/site", Target: "/host/site"},
		{Type: mount.TypeBind, Source: "/host/site/shared", Target: "/host/site/shared"},
		{Type: mount.TypeBind, Source: "/host/other:project", Target: "/host/other:project"},
	}
	if !reflect.DeepEqual(host.Mounts, want) || config.WorkingDir != cfg.Dir {
		t.Fatalf("unexpected mount configuration: %v %v", config, host)
	}
	var info container.InspectResponse
	if err := json.Unmarshal([]byte(`{"Image":"sha","Config":{"WorkingDir":"/host/site"},"HostConfig":{"NetworkMode":"none","CapDrop":["MKNOD","NET_RAW"],"SecurityOpt":["no-new-privileges"]},"Mounts":[
      {"Type":"bind","Source":"/host/other:project","Destination":"/host/other:project","RW":true},
      {"Type":"bind","Source":"/host/site","Destination":"/host/site","RW":true},
      {"Type":"bind","Source":"/host/site/shared","Destination":"/host/site/shared","RW":true}
    ]}`), &info); err != nil {
		t.Fatal(err)
	}
	if !containerMatches(&info, cfg, "sha") {
		t.Fatal("matching mounts should be reusable")
	}
	fewer := cfg
	fewer.ExtraDirs = nil
	if containerMatches(&info, fewer, "sha") {
		t.Fatal("container still mounts a directory no longer declared")
	}
	info.Config.WorkingDir = "/workspace"
	if containerMatches(&info, cfg, "sha") {
		t.Fatal("container with another working directory should not be reused")
	}
	info.Config.WorkingDir = cfg.Dir
	info.Mounts[0].Source = "/wrong"
	if containerMatches(&info, cfg, "sha") {
		t.Fatal("container mounts the wrong source for a secondary directory")
	}
}

// Docker 不肯挂载某个目录时, 报错换成能照着做的一句话, 写的是原文里挂不上的那个路径: 没共享的写去哪里加共享, Docker 说挂载源不存在
// 而宿主机上有的 (Docker Desktop 看不到没共享的路径, 如 /Applications 下的) 也是没共享, 宿主机上也没有的写目录不在了;
// 别的错误原样, 原错误仍在 Unwrap 里. 报错原文录自 Docker Desktop for Mac 与 Docker Engine 的回答.
func TestDockerMountRefusalsSayWhatToDo(t *testing.T) {
	const notShared = "Docker does not share the directory %s; add it under Settings → Resources → File sharing in Docker Desktop"
	denied := errors.New("Error response from daemon: Mounts denied: \nThe path /Volumes/work/site is not shared from the host and is not known to Docker.\nYou can configure shared paths from Docker -> Preferences... -> Resources -> File Sharing.\nSee https://docs.docker.com/desktop/mac for more info.")
	got := explainMount(denied)
	if got.Error() != fmt.Sprintf(notShared, "/Volumes/work/site") {
		t.Fatalf("没共享的路径: %q", got.Error())
	}
	if !errors.Is(got, denied) {
		t.Fatalf("原错误留在 Unwrap 里: %v", got)
	}
	missing := func(dir string) error {
		return errors.New(`Error response from daemon: invalid mount config for type "bind": bind source path does not exist: ` + dir)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if got := explainMount(missing(gone)); got.Error() != "the directory is gone: "+gone {
		t.Fatalf("挂载源不在: %q", got.Error())
	}
	if got := explainMount(missing("/host_mnt" + gone)); got.Error() != "the directory is gone: "+gone {
		t.Fatalf("Docker Desktop 写成 /host_mnt 下的路径时写宿主机上的路径: %q", got.Error())
	}
	unshared := t.TempDir()
	if got := explainMount(missing(unshared)); got.Error() != fmt.Sprintf(notShared, unshared) {
		t.Fatalf("宿主机上有而 Docker 看不到的是没共享: %q", got.Error())
	}
	other := errors.New("Error response from daemon: no space left on device")
	if got := explainMount(other); got != other {
		t.Fatalf("别的错误原样: %v", got)
	}
	if explainMount(nil) != nil {
		t.Fatal("nil 原样")
	}
}

// 工作空间目录挂在同一路径与容器的 ~/.ocellus, 其中的检查点在两处都只读; 落在工作空间目录里的工作目录 (files/) 随它挂进来, 不另挂;
// 宿主机上工作空间目录本来就在容器的 ~/.ocellus 之下时 (以 root 运行的 Linux) 只挂同一路径.
func TestTheWorkspaceDirectoryIsMountedAtItsPathAndAtTheContainersOcellusDirectory(t *testing.T) {
	type m struct {
		source, target string
		ro             bool
	}
	got := func(cfg Config) []m {
		var out []m
		for _, b := range cfg.binds() {
			out = append(out, m{b.Source, b.Target, b.ReadOnly})
		}
		return out
	}
	ocellus := "/Users/me/.ocellus/workspaces/9"
	managed := Config{Dir: ocellus + "/files", OcellusDir: ocellus}
	want := []m{
		{ocellus, ocellus, false}, {ocellus + "/checkpoints.git", ocellus + "/checkpoints.git", true},
		{ocellus, "/root/.ocellus", false}, {ocellus + "/checkpoints.git", "/root/.ocellus/checkpoints.git", true},
	}
	if g := got(managed); !reflect.DeepEqual(g, want) {
		t.Fatalf("managed workspace mounts:\n got %v\nwant %v", g, want)
	}
	chosen := Config{Dir: "/Users/me/project", ExtraDirs: []string{"/Users/me/data"}, OcellusDir: ocellus}
	want = append([]m{{"/Users/me/project", "/Users/me/project", false}, {"/Users/me/data", "/Users/me/data", false}}, want...)
	if g := got(chosen); !reflect.DeepEqual(g, want) {
		t.Fatalf("chosen directory mounts:\n got %v\nwant %v", g, want)
	}
	root := "/root/.ocellus/workspaces/9"
	asRoot := Config{Dir: root + "/files", OcellusDir: root}
	want = []m{{root, root, false}, {root + "/checkpoints.git", root + "/checkpoints.git", true}}
	if g := got(asRoot); !reflect.DeepEqual(g, want) {
		t.Fatalf("root host mounts:\n got %v\nwant %v", g, want)
	}
}
