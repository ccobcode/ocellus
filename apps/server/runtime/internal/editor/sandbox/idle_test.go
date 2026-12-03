package sandbox

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// 闲置判定只看工作空间本身: 有命令在执行不停; 最近有活动不停; 容器里还有常驻进程以外的进程 (后台 shell, 命令留下的进程) 不停;
// 都没有才停, 停的是容器 (stop), 不是删除. 容器没在运行时什么也不做.
func TestStopWhenIdleOnlyStopsAWorkspaceNobodyIsWorkingIn(t *testing.T) {
	dir := t.TempDir()
	socket, daemon := newFakeDockerd(t, dir)
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: "c", Image: "img", DockerSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	// "闲置够了" 用 0 表示: 活动时刻记的是墙上时钟, 有的系统只精确到微秒, 紧挨着的几步会落在同一刻.
	stops := func() int {
		daemon.mu.Lock()
		defer daemon.mu.Unlock()
		return daemon.stops
	}

	// 一条命令在执行 (假守护进程的第一条 exec 一直挂着): 闲置时长再短也不停
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan Result, 1)
	go func() { done <- b.Run(runCtx, Exec{Command: "sleep 600", Out: io.Discard}) }()
	<-daemon.started
	if stopped, err := b.StopWhenIdle(ctx, 0); stopped || err != nil || stops() != 0 {
		t.Fatalf("有命令在执行时不停: %v %v", stopped, err)
	}
	cancel()
	<-done

	// 命令刚结束: 还没闲置够
	if stopped, _ := b.StopWhenIdle(ctx, time.Hour); stopped || stops() != 0 {
		t.Fatal("最近有活动时不停")
	}

	// 闲置够了, 但容器里还有别的进程
	daemon.mu.Lock()
	daemon.procs = append(daemon.procs, "python3 -m http.server 20000")
	daemon.mu.Unlock()
	if stopped, _ := b.StopWhenIdle(ctx, 0); stopped || stops() != 0 {
		t.Fatal("容器里还有进程在跑时不停")
	}

	// 只剩常驻的 init 与 sleep: 停
	daemon.mu.Lock()
	daemon.procs = daemon.procs[:2]
	daemon.mu.Unlock()
	if stopped, err := b.StopWhenIdle(ctx, 0); !stopped || err != nil || stops() != 1 {
		t.Fatalf("闲置的容器要停: %v %v, stop %d 次", stopped, err, stops())
	}
	// 已经停了: 不再停一次
	if stopped, err := b.StopWhenIdle(ctx, 0); stopped || err != nil || stops() != 1 {
		t.Fatalf("没在运行的容器什么也不做: %v %v", stopped, err)
	}

	var local *Box
	if stopped, err := local.StopWhenIdle(ctx, 0); stopped || err != nil {
		t.Fatal("没有执行环境时什么也不做")
	}
}

func TestResidentProcesses(t *testing.T) {
	for cmd, want := range map[string]bool{
		"/sbin/docker-init -- sleep infinity": true,
		"sleep infinity":                      true,
		"sleep 600":                           false,
		"bash -lc trap '' HUP":                false,
		"nc -lvnp 20000":                      false,
	} {
		if resident(cmd) != want {
			t.Errorf("resident(%q) = %v", cmd, !want)
		}
	}
}

// 真容器: 命令留下的进程挡住停机; 进程没了才停; 停的容器出现在运行列表之外, 下一条命令把它拉起来照常执行.
func TestDockerIdleWorkspaceStopsAndComesBackOnTheNextCommand(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	dir := t.TempDir()
	workspace := int64(900_000_000 + os.Getpid())
	name := fmt.Sprintf("ocellus-sandbox-idle-%d", os.Getpid())
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: workspace, Image: testImage(), DockerSocket: testSocket()})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	ctx := context.Background()
	running := func() bool {
		ids, err := RunningWorkspaces(ctx, testSocket(), "")
		if err != nil {
			t.Fatal(err)
		}
		return slices.Contains(ids, workspace)
	}

	if res := b.Run(ctx, Exec{Command: "nohup sleep 300 >/dev/null 2>&1 &", Out: io.Discard}); res.ExitCode != 0 || res.Err != nil {
		t.Fatalf("留下一个后台进程: %+v", res)
	}
	if !running() {
		t.Fatal("运行中的沙箱要列出来")
	}
	if stopped, err := b.StopWhenIdle(ctx, time.Nanosecond); stopped || err != nil {
		t.Fatalf("命令留下的进程还在跑, 不停: %v %v", stopped, err)
	}
	if res := b.Run(ctx, Exec{Command: "pkill sleep; true", Out: io.Discard}); res.Err != nil {
		t.Fatalf("杀掉留下的进程: %+v", res)
	}
	time.Sleep(300 * time.Millisecond)
	var stopped bool
	for range 20 { // 刚才那条命令的 exec 进程可能还没从进程表里消失
		if stopped, err = b.StopWhenIdle(ctx, time.Nanosecond); stopped || err != nil {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if !stopped || err != nil || running() {
		t.Fatalf("没人干活的沙箱要停: %v %v", stopped, err)
	}
	if res := b.Run(ctx, Exec{Command: "echo back", Out: io.Discard}); res.ExitCode != 0 || res.Err != nil || !running() {
		t.Fatalf("停了之后下一条命令照常执行: %+v", res)
	}
}

// 闲置检查按工作空间标签列出这个实例运行中的沙箱: 角色标签是什么值都列得出, 别的实例的与没有工作空间标签的容器不列.
func TestRunningWorkspacesListsThisInstancesSandboxes(t *testing.T) {
	containers := []map[string]string{
		{labelWorkspace: "12", labelRole: "workspace-kali", labelInstance: "a1"},
		{labelWorkspace: "13", labelRole: roleWorkspace, labelInstance: "a1"},
		{labelWorkspace: "12", labelRole: roleWorkspace, labelInstance: "b2"},
		{"com.docker.compose.service": "test-db"},
	}
	// 同 Docker 的 label 过滤: 几条都要满足, 只写键的要有这个标签, 写了 键=值 的要值相等.
	matches := func(labels map[string]string, filters map[string]bool) bool {
		for f := range filters {
			k, v, hasValue := strings.Cut(f, "=")
			got, ok := labels[k]
			if !ok || hasValue && got != v {
				return false
			}
		}
		return true
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1.43/containers/json", func(w http.ResponseWriter, r *http.Request) {
		var filters map[string]map[string]bool
		_ = json.Unmarshal([]byte(r.URL.Query().Get("filters")), &filters)
		out := []map[string]any{}
		for _, labels := range containers {
			if matches(labels, filters["label"]) {
				out = append(out, map[string]any{"Labels": labels})
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	ids, err := RunningWorkspaces(context.Background(), fakeEngine(t, mux), "a1")
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(ids)
	if !slices.Equal(ids, []int64{12, 13}) {
		t.Fatalf("只列这个实例的沙箱, 别的实例与别的容器不列: %v", ids)
	}
}
