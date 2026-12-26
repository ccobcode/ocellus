package sandbox

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
)

// processRunning 报告宿主机上有没有命令行里带 marker 的进程。
func processRunning(t *testing.T, marker string) bool {
	t.Helper()
	out, err := exec.Command("ps", "-axo", "command").Output()
	if err != nil {
		t.Fatal(err)
	}
	return strings.Contains(string(out), marker)
}

func shortKillGrace(t *testing.T, d time.Duration) {
	t.Helper()
	old := killGrace
	killGrace = d
	t.Cleanup(func() { killGrace = old })
}

// 本地模式：ctx 结束时杀掉这条命令的整个进程组，不是只杀 shell —— 它派生的后台进程不会留在宿主机上继续跑。
// 忽略 TERM 的进程在宽限期之后被 KILL。
func TestCancelingALocalCommandKillsItsWholeProcessGroup(t *testing.T) {
	shortKillGrace(t, 300*time.Millisecond)
	for name, script := range map[string]string{
		"派生的后台进程":     "sleep %d & sleep %d; wait",
		"忽略 TERM 的进程": "trap '' TERM; sleep %d & sleep %d; wait",
	} {
		t.Run(name, func(t *testing.T) {
			marker := fmt.Sprintf("sleep %d", 30000+rand.IntN(20000))
			n := strings.TrimPrefix(marker, "sleep ")
			var num int
			fmt.Sscan(n, &num)
			b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan Result, 1)
			go func() { done <- b.Run(ctx, Exec{Command: fmt.Sprintf(script, num, num), Out: io.Discard}) }()
			deadline := time.Now().Add(5 * time.Second)
			for !processRunning(t, marker) {
				if time.Now().After(deadline) {
					cancel()
					t.Fatal("命令没有跑起来")
				}
				time.Sleep(20 * time.Millisecond)
			}
			began := time.Now()
			cancel()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Fatal("取消之后 Run 没有返回")
			}
			if d := time.Since(began); d > 5*time.Second {
				t.Fatalf("取消之后应在宽限期之后很快返回: %v", d)
			}
			time.Sleep(200 * time.Millisecond)
			if processRunning(t, marker) {
				_ = exec.Command("pkill", "-f", marker).Run() // 清理，免得测试泄漏进程
				t.Fatalf("取消之后命令派生的进程 (%s) 还在跑", marker)
			}
		})
	}
}

// 没有被取消的命令照常跑完，退出码与输出原样。
func TestALocalCommandThatIsNotCancelledRunsToTheEnd(t *testing.T) {
	b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	res := b.Run(context.Background(), Exec{Command: "echo out; echo err >&2; exit 3", Out: &out})
	if res.ExitCode != 3 || res.Err != nil || !strings.Contains(out.String(), "out") || !strings.Contains(out.String(), "err") {
		t.Fatalf("res = %+v, 输出 %q", res, out.String())
	}
}

// 输出边跑边写，不等进程退出；标记进了进程环境。
func TestALocalCommandStreamsItsOutputAndCarriesTheMarks(t *testing.T) {
	b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	r, w := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	go func() {
		res := b.Run(ctx, Exec{Command: `echo "$OCELLUS_TEST_MARK"; sleep 30`, Marks: []string{"OCELLUS_TEST_MARK=m1"}, Out: w})
		done <- res
	}()
	// 测试结束之前等 Run 返回：留着它会和下一个测试改 killGrace 撞上。
	defer func() {
		cancel()
		_ = r.Close()
		<-done
	}()
	line := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := r.Read(buf)
		line <- strings.TrimSpace(string(buf[:n]))
	}()
	select {
	case got := <-line:
		if got != "m1" {
			t.Fatalf("进程环境里的标记: %q", got)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("进程还没退出时输出就应该写出来")
	}
	select {
	case <-done:
		t.Fatal("进程还在跑, Run 不该返回")
	default:
	}
}

// 进程退出之后，拿着输出管道的后台进程不能让 Run 一直等。
func TestALocalBackgroundProcessDoesNotHoldRunOpen(t *testing.T) {
	shortKillGrace(t, 200*time.Millisecond)
	b, err := New(Config{Mode: ModeLocal, Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	marker := fmt.Sprintf("sleep %d", 30000+rand.IntN(20000))
	t.Cleanup(func() { _ = exec.Command("pkill", "-f", marker).Run() })
	done := make(chan Result, 1)
	go func() { done <- b.Run(context.Background(), Exec{Command: marker + " & exit 0", Out: io.Discard}) }()
	select {
	case res := <-done:
		if res.ExitCode != 0 || res.Err != nil {
			t.Fatalf("主进程正常退出: %+v", res)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("后台进程拿着输出管道, Run 一直不返回")
	}
}

// fakeEngine 在 /tmp 下的 unix socket 上起一个假的 Docker Engine，返回 socket 路径。/_ping 报 API 1.43（Docker 24、早于 25 的 Engine）：
// 客户端协商到这个版本，其余请求按 /v1.43/... 交给 mux。
func fakeEngine(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	sockDir, err := os.MkdirTemp("/tmp", "ocellusdk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	socket := filepath.Join(sockDir, "d.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Api-Version", "1.43")
		_, _ = io.WriteString(w, "OK")
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return socket
}

// upgradeRaw 照 Docker 的写法把执行连接升级成原始流（101），返回底层连接。
func upgradeRaw(t *testing.T, w http.ResponseWriter) net.Conn {
	t.Helper()
	conn, buf, err := http.NewResponseController(w).Hijack()
	if err != nil {
		t.Error(err)
		return nil
	}
	_, _ = buf.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
	_ = buf.Flush()
	return conn
}

// fakeDockerd 是一个只会回答 exec 与闲置检查相关请求的 Docker 守护进程（unix socket）：第一次 exec 的 start 一直挂着，直到客户端断开（模拟一条在跑的命令），
// 其余的 exec 升级连接后立刻结束。记下每次 exec 创建的 Cmd。top 回答 procs 里的命令行（stopped 时回 409，同容器没在运行），stop 只计数。
type fakeDockerd struct {
	mu      sync.Mutex
	cmds    [][]string
	envs    [][]string
	started chan struct{} // 第一条命令的 start 到了
	once    sync.Once
	procs   []string
	devices string // 容器的 HostConfig.Devices（JSON）
	stopped bool
	stops   int
	stopOf  string // 最近一次 stop 指名的容器
}

func newFakeDockerd(t *testing.T, dir string) (socket string, d *fakeDockerd) {
	t.Helper()
	d = &fakeDockerd{started: make(chan struct{}), procs: []string{"/sbin/docker-init -- sleep infinity", "sleep infinity"}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1.43/images/{img}/json", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"Id":"sha:1"}`) })
	mux.HandleFunc("GET /v1.43/containers/{name}/json", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		fmt.Fprintf(w, `{"Id":"c1","Image":"sha:1","State":{"Running":%t},"Config":{"WorkingDir":%q},"HostConfig":{"Devices":%s,"NetworkMode":"none","CapDrop":["CAP_MKNOD","CAP_NET_RAW"],"SecurityOpt":["no-new-privileges"]},"Mounts":[{"Type":"bind","Destination":%q,"Source":%q,"RW":true}]}`, !d.stopped, WorkspaceMountPath(dir), cmp.Or(d.devices, "null"), WorkspaceMountPath(dir), dir)
	})
	mux.HandleFunc("POST /v1.43/containers/{name}/exec", func(w http.ResponseWriter, r *http.Request) {
		var body container.ExecCreateRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		d.mu.Lock()
		d.cmds = append(d.cmds, body.Cmd)
		d.envs = append(d.envs, body.Env)
		id := len(d.cmds)
		d.mu.Unlock()
		fmt.Fprintf(w, `{"Id":"e%d"}`, id)
	})
	mux.HandleFunc("POST /v1.43/exec/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "e1" {
			d.once.Do(func() { close(d.started) })
			<-r.Context().Done() // 命令一直在跑，直到客户端断开
			return
		}
		if conn := upgradeRaw(t, w); conn != nil {
			_ = conn.Close()
		}
	})
	mux.HandleFunc("GET /v1.43/exec/{id}/json", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"ExitCode":0}`) })
	mux.HandleFunc("GET /v1.43/containers/{name}/top", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		defer d.mu.Unlock()
		if d.stopped {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			fmt.Fprint(w, `{"message":"container is not running"}`)
			return
		}
		rows := make([][]string, len(d.procs))
		for i, c := range d.procs {
			rows[i] = []string{"root", strconv.Itoa(i + 1), "0", "0", "10:00", "?", "00:00:00", c}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Titles": []string{"UID", "PID", "PPID", "C", "STIME", "TTY", "TIME", "CMD"}, "Processes": rows})
	})
	mux.HandleFunc("POST /v1.43/containers/{name}/stop", func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		d.stops++
		d.stopped = true
		d.stopOf = r.PathValue("name")
		d.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return fakeEngine(t, mux), d
}

func (d *fakeDockerd) execs() [][]string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([][]string(nil), d.cmds...)
}

// docker 模式：取消只断开 exec 的连接，容器里的进程还在跑 —— 取消之后要再 exec 一次，按标记回收（先 TERM，再 KILL）；
// 这次 exec 不能用已经取消的 ctx（用了请求发不出去，进程就杀不掉），也不能带标记（否则扫到自己）。
func TestCancelingADockerCommandReapsItsMark(t *testing.T) {
	shortKillGrace(t, time.Second)
	dir := t.TempDir()
	socket, daemon := newFakeDockerd(t, dir)
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: "c", Image: "img", DockerSocket: socket})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Result, 1)
	go func() {
		done <- b.Run(ctx, Exec{Command: "sleep 600", Marks: []string{"OCELLUS_CALL=toolu_1", "OCELLUS_SESSION=7"}, Out: io.Discard})
	}()
	select {
	case <-daemon.started:
	case <-time.After(10 * time.Second):
		t.Fatal("命令没有发到守护进程")
	}
	cancel()
	select {
	case res := <-done:
		if res.ExitCode != -1 || res.Err == nil {
			t.Fatalf("被取消的命令: %+v", res)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("取消之后 Run 没有返回")
	}

	execs := daemon.execs()
	if len(execs) != 2 {
		t.Fatalf("应有两次 exec: 命令本身, 和取消之后回收进程的那次: %v", execs)
	}
	run, reap := strings.Join(execs[0], " "), strings.Join(execs[1], " ")
	if !strings.Contains(run, "sleep 600") {
		t.Fatalf("命令: %s", run)
	}
	if !strings.Contains(reap, "OCELLUS_CALL=toolu_1") || !strings.Contains(reap, "kill -TERM") || !strings.Contains(reap, "kill -KILL") {
		t.Fatalf("回收要按第一个标记, 先 TERM 后 KILL: %s", reap)
	}
	daemon.mu.Lock()
	defer daemon.mu.Unlock()
	if env := strings.Join(daemon.envs[0], " "); !strings.Contains(env, "OCELLUS_CALL=toolu_1") || !strings.Contains(env, "OCELLUS_SESSION=7") {
		t.Fatalf("标记要进进程环境: %s", env)
	}
	if env := strings.Join(daemon.envs[1], " "); strings.Contains(env, "OCELLUS_") {
		t.Fatalf("回收的那次 exec 不能带标记, 否则扫到自己: %s", env)
	}
}

// 真容器（有 Docker 才跑）：取消之后容器里的进程真的结束，忽略 TERM 的和 setsid 出去的也一样；按标记回收能扫到脱离进程组的子孙。
func TestCancelingADockerCommandKillsTheProcessesInTheContainer(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	shortKillGrace(t, time.Second)
	dir := t.TempDir()
	name := fmt.Sprintf("ocellus-sandbox-cancel-%d", os.Getpid())
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: 1, Image: testImage(), DockerSocket: testSocket()})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	if err := b.Ensure(context.Background()); err != nil {
		t.Skipf("容器起不来: %v", err)
	}
	for name, script := range map[string]string{
		"派生的后台进程":        "sleep %d & sleep %d; wait",
		"忽略 TERM 的进程":    "trap '' TERM; sleep %d & sleep %d; wait",
		"setsid 出去的进程":   "setsid sleep %d >/dev/null 2>&1 </dev/null & sleep %d; wait",
		"nohup 与 setsid": "(setsid nohup sleep %d >/dev/null 2>&1 </dev/null &); sleep %d; wait",
	} {
		marker := 30000 + rand.IntN(20000)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan Result, 1)
		go func() {
			done <- b.Run(ctx, Exec{Command: fmt.Sprintf(script, marker, marker), Marks: []string{fmt.Sprintf("OCELLUS_CALL=%d", marker)}, Out: io.Discard})
		}()
		// 方括号让 pgrep 匹配不到包着它的这条 shell 自己的命令行。
		running := func() bool {
			res := b.Run(context.Background(), Exec{Command: fmt.Sprintf("pgrep -f '[s]leep %d' >/dev/null", marker), Out: io.Discard})
			return res.ExitCode == 0
		}
		deadline := time.Now().Add(10 * time.Second)
		for !running() {
			if time.Now().After(deadline) {
				cancel()
				t.Fatalf("%s: 命令没有跑起来", name)
			}
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
		<-done
		time.Sleep(500 * time.Millisecond)
		if running() {
			t.Fatalf("%s: 取消之后容器里的进程还在跑", name)
		}
	}
}

// 真容器：输出边跑边读，退出码透传；写满管道的命令不会因为输出多就停住或提前返回。
func TestDockerStreamsLargeOutputAndReportsTheExitCode(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	dir := t.TempDir()
	name := fmt.Sprintf("ocellus-sandbox-stream-%d", os.Getpid())
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: 1, Image: testImage(), DockerSocket: testSocket()})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	var n countWriter
	res := b.Run(context.Background(), Exec{Command: "head -c 8000000 /dev/zero | tr '\\0' x; exit 3", Out: &n})
	if res.ExitCode != 3 || res.Err != nil || n < 8000000 {
		t.Fatalf("res = %+v, 读到 %d 字节", res, n)
	}
}

// 真容器：命令的 shell 退出时伪终端发 HUP，手写的 & 与 nohup 不能被终止，启动慢的也一样；留下的进程能按标记回收。
func TestDockerBackgroundProcessesSurviveTheShellAndCanBeReaped(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	shortKillGrace(t, time.Second)
	dir := t.TempDir()
	name := fmt.Sprintf("ocellus-sandbox-hup-%d", os.Getpid())
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: 1, Image: testImage(), DockerSocket: testSocket()})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	ctx := context.Background()
	running := func(pattern string) int {
		var out strings.Builder
		b.Run(ctx, Exec{Command: fmt.Sprintf("pgrep -fc '%s'", pattern), Out: &out})
		var n int
		fmt.Sscan(strings.TrimSpace(out.String()), &n)
		return n
	}
	for i, script := range []string{
		"sleep %d & echo started",
		"sleep %d >/dev/null 2>&1 &",
		"nohup sleep %d >/dev/null 2>&1 & echo started",
		"setsid nohup sleep %d >/dev/null 2>&1 </dev/null &",
		// 让 nohup 的页缓存失效：启动慢的 nohup 也不能输给 HUP。
		"dd if=$(command -v nohup) iflag=nocache count=0 2>/dev/null; nohup sleep %d >/dev/null 2>&1 &",
	} {
		for j := 0; j < 8; j++ {
			n := 30000 + i*100 + j
			res := b.Run(ctx, Exec{Command: fmt.Sprintf(script, n), Marks: []string{"OCELLUS_CALL=hup"}, Out: io.Discard})
			if res.ExitCode != 0 || res.Err != nil {
				t.Fatalf("%s: %+v", script, res)
			}
		}
	}
	time.Sleep(time.Second)
	if got := running(`^[s]leep 30[0-9]{3}$`); got != 5*8 {
		t.Fatalf("留下的进程都应该活着: %d/%d", got, 5*8)
	}
	if err := b.Reap(ctx, "OCELLUS_CALL=hup"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	if got := running(`^[s]leep 30[0-9]{3}$`); got != 0 {
		t.Fatalf("按标记回收之后还有 %d 个", got)
	}
}

// 真容器：伪终端不把换行转成 \r\n，输出文件是普通的行尾；命令自己的退出码不受前面几行影响。
func TestDockerOutputUsesPlainNewlines(t *testing.T) {
	if os.Getenv("AGENT_SANDBOX_DOCKER_TEST") == "" {
		t.Skip("AGENT_SANDBOX_DOCKER_TEST 未设置")
	}
	dir := t.TempDir()
	name := fmt.Sprintf("ocellus-sandbox-newline-%d", os.Getpid())
	b, err := New(Config{Mode: ModeDocker, Dir: dir, Name: name, WorkspaceID: 1, Image: testImage(), DockerSocket: testSocket()})
	if err != nil {
		t.Skipf("没有可用的 docker: %v", err)
	}
	t.Cleanup(func() { _ = b.Remove(context.Background()) })
	var out strings.Builder
	res := b.Run(context.Background(), Exec{Command: "echo first; echo second; exit 5", Out: &out})
	if res.ExitCode != 5 || res.Err != nil || out.String() != "first\nsecond\n" {
		t.Fatalf("res = %+v, 输出 %q", res, out.String())
	}
}

type countWriter int64

func (c *countWriter) Write(p []byte) (int, error) { *c += countWriter(len(p)); return len(p), nil }

// testSocket 是真容器测试连的 docker socket: AGENT_SANDBOX_DOCKER_SOCKET，为空时用默认的。
func testSocket() string { return os.Getenv("AGENT_SANDBOX_DOCKER_SOCKET") }

// testImage 是真容器测试用的镜像：默认 alpine，可以用 AGENT_SANDBOX_TEST_IMAGE 换成 ocellus-sandbox:latest。
func testImage() string {
	if v := os.Getenv("AGENT_SANDBOX_TEST_IMAGE"); v != "" {
		return v
	}
	return "alpine:latest"
}
