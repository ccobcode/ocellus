package sandbox

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"
)

func TestLocalRun(t *testing.T) {
	dir := t.TempDir()
	b, err := New(Config{Mode: ModeLocal, Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	res := b.Run(context.Background(), Exec{Command: "echo ok", Out: &out})
	if res.ExitCode != 0 || res.Err != nil || strings.TrimSpace(out.String()) != "ok" {
		t.Fatalf("res = %+v, 输出 %q", res, out.String())
	}
}

// local 模式的命令继承进程环境 (Ocellus 自己的变量启动时已经清掉, 见 internal/config), 再加上执行环境的变量.
func TestLocalRunInheritsTheProcessEnvironment(t *testing.T) {
	t.Setenv("USER_PROJECT_TOKEN", "kept")
	b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir(), Env: func() []string { return []string{"SANDBOX_VAR=given"} }})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if res := b.Run(context.Background(), Exec{Command: "env", Out: &out}); res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("res = %+v", res)
	}
	env := out.String()
	if !strings.Contains(env, "USER_PROJECT_TOKEN=kept") || !strings.Contains(env, "SANDBOX_VAR=given") {
		t.Fatalf("env:\n%s", env)
	}
}

func TestContainerMatchesImageID(t *testing.T) {
	dir := t.TempDir()
	info := &container.InspectResponse{
		Image:      "sha256:new",
		Config:     &container.Config{WorkingDir: WorkspaceMountPath(dir)},
		HostConfig: &container.HostConfig{NetworkMode: "none", CapDrop: []string{"MKNOD", "NET_RAW"}, SecurityOpt: []string{"no-new-privileges:true"}},
		Mounts:     []container.MountPoint{{Type: mount.TypeBind, Source: dir, Destination: WorkspaceMountPath(dir), RW: true}},
	}
	cfg := Config{Image: "ocellus-sandbox:latest", Dir: dir}
	if containerMatches(info, cfg, "sha256:old") {
		t.Fatal("镜像已重建时应当重建容器")
	}
	if !containerMatches(info, cfg, "sha256:new") {
		t.Fatal("镜像与挂载都一致时不应重建")
	}
	info.Mounts[0].Source = t.TempDir()
	if containerMatches(info, cfg, "sha256:new") {
		t.Fatal("挂载源不同时应当重建容器")
	}
	info.Mounts[0].Source = dir
	info.HostConfig.NetworkMode = "bridge"
	if containerMatches(info, cfg, "sha256:new") {
		t.Fatal("网络和配置不同时应当重建容器")
	}
	info.HostConfig.NetworkMode, info.HostConfig.CapDrop = "none", []string{"MKNOD"}
	if containerMatches(info, cfg, "sha256:new") {
		t.Fatal("没去掉 NET_RAW 的容器应当重建")
	}
	info.HostConfig.CapDrop, info.HostConfig.SecurityOpt = []string{"MKNOD", "NET_RAW"}, nil
	if containerMatches(info, cfg, "sha256:new") {
		t.Fatal("没开 no-new-privileges 的容器应当重建")
	}
}

// 执行模式只有 docker 与 local; 空是测试用的零值 (没有执行环境), 其它值 (如 off, sandbox) 报错, 不悄悄当成别的模式.
func TestOnlyDockerAndLocalAreModes(t *testing.T) {
	if b, err := New(Config{Dir: t.TempDir()}); b != nil || err != nil {
		t.Fatalf("Mode 为空不起执行环境: %v, %v", b, err)
	}
	for _, mode := range []Mode{"off", "sandbox", "Docker", "remote"} {
		b, err := New(Config{Mode: mode, Dir: t.TempDir()})
		if b != nil || err == nil || !strings.Contains(err.Error(), string(mode)) || !strings.Contains(err.Error(), "docker") || !strings.Contains(err.Error(), "local") {
			t.Fatalf("模式 %q 应报错并说明只能是 docker 或 local: %v, %v", mode, b, err)
		}
	}
}

func TestDockerRequiresSocket(t *testing.T) {
	if _, err := New(Config{Mode: ModeDocker, Dir: t.TempDir(), DockerSocket: "/tmp/ocellus-no-such-docker.sock"}); err == nil {
		t.Fatal("缺少 docker socket 应当报错")
	}
}

func TestDockerPersistentContainer(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("mounted"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("ocellus-sandbox-test-%d", os.Getpid())
	b, err := New(Config{
		Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: 1,
		Image: testImage(), DockerSocket: testSocket(),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	if err := b.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		var out strings.Builder
		res := b.Run(context.Background(), Exec{Command: "echo from-container && cat hello.txt", Out: &out})
		if res.ExitCode != 0 || !strings.Contains(out.String(), "from-container") || !strings.Contains(out.String(), "mounted") {
			t.Fatalf("run %d = %+v, 输出 %q", i, res, out.String())
		}
	}
}

func TestDockerPullImage(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	api, err := newDockerAPI(testSocket())
	if err != nil {
		t.Fatal(err)
	}
	if id, err := api.ensureImage(context.Background(), "hello-world:latest"); err != nil || id == "" {
		t.Fatalf("id=%q err=%v", id, err)
	}
}

func TestWithin(t *testing.T) {
	if !Within("/a/b/c", "/a/b") || !Within("/a/b", "/a/b") {
		t.Error("/a/b 与 /a/b/c 应判为在 /a/b 内")
	}
	if Within("/a/x", "/a/b") {
		t.Error("/a/x 不应在 /a/b 内")
	}
	if Within("/a/b/../../etc", "/a/b") {
		t.Error("穿越路径不应判为在内")
	}
}
