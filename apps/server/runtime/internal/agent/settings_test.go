package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/runtime/internal/agent/config"
	"github.com/ccobcode/ocellus/runtime/internal/agent/harness"
	"github.com/ccobcode/ocellus/runtime/internal/agent/llm"
	"github.com/ccobcode/ocellus/runtime/internal/agent/role"
	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 设置页的默认值就是 harness 与模型适配器自己的默认值，原样换得回去；默认值本身合规。
func TestDefaultSettingsAreTheRuntimeDefaults(t *testing.T) {
	s := DefaultSettings()
	if err := validateSettings(s); err != nil {
		t.Fatal(err)
	}
	if got, want := harnessConfig(s, ""), harness.DefaultConfig(); got != want {
		t.Fatalf("harness config\ngot  %+v\nwant %+v", got, want)
	}
	if c := llmConfig(s); c.MaxRetries != llm.DefaultMaxRetries || c.RequestTimeout != llm.DefaultRequestTimeout || c.IdleTimeout != llm.DefaultIdleTimeout {
		t.Fatalf("模型请求: %+v", c)
	}
	s.Model.MaxRetries = 0
	if c := llmConfig(s); c.MaxRetries >= 0 {
		t.Fatalf("重试 0 次要换成适配器的不重试 (负数), 得到 %d", c.MaxRetries)
	}
}

func TestMaxTurnsSettingsAcceptOnlyMinusOneAsUnlimited(t *testing.T) {
	for _, tc := range []struct {
		def, max int
		valid    bool
	}{
		{def: -1, max: 500, valid: true},
		{def: 60, max: -1, valid: true},
		{def: -1, max: -1, valid: true},
		{def: -2, max: 500, valid: false},
		{def: 60, max: -2, valid: false},
		{def: 0, max: 500, valid: false},
	} {
		s := DefaultSettings()
		s.Session.MaxTurns, s.Session.MaxTurnsMax = tc.def, tc.max
		if err := validateSettings(s); (err == nil) != tc.valid {
			t.Errorf("default=%d max=%d valid=%v: %v", tc.def, tc.max, tc.valid, err)
		}
	}
}

// 执行模式只接受 docker 与 local；docker 模式下镜像不能空，docker socket 留空时由沙箱现找。
func TestSandboxModeAndImageValidation(t *testing.T) {
	for _, tc := range []struct {
		name                string
		mode, image, socket string
		valid               bool
	}{
		{name: "docker 全填", mode: "docker", image: "ocellus-sandbox:latest", socket: "/var/run/docker.sock", valid: true},
		{name: "local 不要求镜像与 socket", mode: "local", image: "", socket: "", valid: true},
		{name: "非法模式", mode: "remote", image: "x", socket: "/s", valid: false},
		{name: "docker 缺镜像", mode: "docker", image: "", socket: "/s", valid: false},
		{name: "docker with a blank socket", mode: "docker", image: "x", socket: "", valid: true},
	} {
		s := DefaultSettings()
		s.Sandbox.Mode, s.Sandbox.Image, s.Sandbox.DockerSocket = tc.mode, tc.image, tc.socket
		if err := validateSettings(s); (err == nil) != tc.valid {
			t.Errorf("%s: valid=%v: %v", tc.name, tc.valid, err)
		}
	}
}

// 不合规的设置一次报出全部问题。
func TestInvalidSettingsReportEveryProblem(t *testing.T) {
	s := DefaultSettings()
	s.Session.RoundTimeout = s.Session.RoundTimeoutMax + 1
	s.Model.RequestTimeout = config.Duration(2 * time.Hour)
	s.Sandbox.Env = "PROXY_URL=http://gw:1\nnot a var"
	s.Assistant.Name = " Sentinel"
	err := validateSettings(s)
	if !errors.Is(err, config.ErrInvalidSettings) {
		t.Fatalf("要报设置不合规: %v", err)
	}
	for _, want := range []string{"session.round_timeout cannot exceed session.round_timeout_max", "model.request_timeout must be over 0 and at most 1h", "sandbox.env: line 2", "assistant.name is 1 to 32 characters"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("缺 %q: %v", want, err)
		}
	}
}

// 第一次启动写入默认值；改了立即生效，重启后读回来的是改后的值；fn 报错或不合规时不落库，也不生效。
func TestSavedSettingsTakeEffectAndSurviveARestart(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	if cur, def := m.Settings(); !reflect.DeepEqual(cur, def) {
		t.Fatalf("第一次启动是默认值: %+v", cur)
	}
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Session.MaxTurns, s.Session.MaxTurnsMax = 5, 7 // BaseRole 没声明轮次，用默认值
		s.Model.MaxRetries = 0
		s.Sandbox.Env = "PROXY_URL=http://gw:1"
		s.Assistant.Name = "Sentinel"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Settings()
	if info := m.Harness.RoleInfo(role.Base); info.DisplayName != "Sentinel" || !strings.Contains(m.Harness.CorePrompt(role.Base), "You are Sentinel,") {
		t.Errorf("助手名字: 显示名 %q", info.DisplayName)
	}
	if n := m.Harness.RoleInfo(role.Base).MaxTurns; n != 5 {
		t.Errorf("Harness 的轮次上限: %d", n)
	}
	if r := m.models.LLM.MaxRetries; r >= 0 {
		t.Errorf("模型请求要不重试: %d", r)
	}
	if names := m.Workspaces.Env.Names(1); len(names) != 1 || names[0] != "PROXY_URL" {
		t.Errorf("沙箱环境变量: %v", names)
	}
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Session.MaxDepth = 0
		return nil
	}); !errors.Is(err, config.ErrInvalidSettings) {
		t.Fatalf("不合规要拒绝: %v", err)
	}
	stop := errors.New("stop")
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Session.MaxDepth = 4
		return stop
	}); err != stop {
		t.Fatalf("fn 的错误原样返回: %v", err)
	}
	if cur, _ := m.Settings(); !reflect.DeepEqual(cur, s) {
		t.Fatalf("拒绝的改动不生效: %+v", cur)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	if cur, _ := m2.Settings(); !reflect.DeepEqual(cur, s) {
		t.Fatalf("重启后读回\n得到 %+v\n期望 %+v", cur, s)
	}
}

// 执行模式从主机改为沙箱（设置页或工作空间自己的一份）后，已打开过的工作空间不再在宿主机上执行。
func TestSandboxModeReachesAnOpenWorkspace(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(ctx)
	dir, err := os.MkdirTemp("/tmp", "ocellusset") // unix socket 的路径有长度上限
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "docker.sock") // 只构造客户端，不连接
	if err := os.WriteFile(socket, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	global := func(mode string) {
		t.Helper()
		if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
			s.Sandbox.Mode, s.Sandbox.DockerSocket = mode, socket
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	expect := func(when string, docker bool) {
		t.Helper()
		if box, err := m.Workspaces.Box(7); err != nil || box.Docker() != docker {
			t.Fatalf("%s: 在容器里执行 = %v, 应为 %v (%v)", when, box.Docker(), docker, err)
		}
	}
	global("local")
	expect("主机模式", false)
	global("docker")
	expect("设置页改为沙箱模式", true)
	global("local")
	expect("设置页改回主机模式", false)
	mode := "docker"
	if err := m.Editor.SaveEnvironment(ctx, 7, workspace.EnvironmentOverride{Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	expect("这个工作空间改为沙箱模式", true)
}

// 模型优先级是切片：校验失败的更新（与控制台一样把 JSON 合并进副本）不能经共用的底层数组改坏现行设置。
func TestRejectedUpdateLeavesPriorityIntact(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(ctx)
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Model.Priority = []string{"1:a", "1:b", "1:c"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	before, _ := m.Settings()
	err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		return json.Unmarshal([]byte(`{"model": {"priority": ["2:x", "2:y"]}, "session": {"max_depth": 0}}`), s)
	})
	if !errors.Is(err, config.ErrInvalidSettings) {
		t.Fatalf("不合规要拒绝: %v", err)
	}
	if after, _ := m.Settings(); !reflect.DeepEqual(after, before) || !reflect.DeepEqual(after.Model.Priority, []string{"1:a", "1:b", "1:c"}) {
		t.Fatalf("拒绝的更新不能改动现行设置\n得到 %+v\n期望 %+v", after, before)
	}
}

// 库里的设置有不认识的字段时照常读出：不认识的忽略，认识的取库里的值，缺的用默认值。
func TestStoredSettingsIgnoreUnknownFields(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	raw := `{"sandbox": {"idle_stop": "5m", "callback_ip": "203.0.113.9", "callback_port": 21000}, "extra": {"on": true}}`
	if err := m.Store.SaveSettings(ctx, []byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	cur, want := m2.Settings()
	want.Sandbox.IdleStop = config.Duration(5 * time.Minute)
	if !reflect.DeepEqual(cur, want) {
		t.Fatalf("读回\n得到 %+v\n期望 %+v", cur, want)
	}
}

// 工作空间自己的一份环境变量只给这个工作空间，不与设置页的合并，空的也算（工作空间不带变量）；改回跟随就用设置页的。写错的不落库，重启后读回来。
func TestWorkspaceEnvOverridesTheSettingsForThatWorkspaceOnly(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Sandbox.Env = "PROXY_URL=http://gw:1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Settings()
	names := func(m *Module, p int64) string { return strings.Join(m.Workspaces.Env.Names(p), ",") }
	if v, err := m.Editor.Env(ctx, 7); err != nil || v.Env != nil || v.Global != s.Sandbox.Env {
		t.Fatalf("没有自己的一份时跟随设置页, 回填用设置页的: %+v %v", v, err)
	}
	own := "# 工作空间的\nTOKEN=x"
	if err := m.Editor.SaveEnv(ctx, 7, &own); err != nil {
		t.Fatal(err)
	}
	empty := ""
	if err := m.Editor.SaveEnv(ctx, 9, &empty); err != nil {
		t.Fatal(err)
	}
	if got := names(m, 7); got != "TOKEN" {
		t.Fatalf("工作空间 7 只带自己的: %s", got)
	}
	if got := names(m, 9); got != "" {
		t.Fatalf("工作空间 9 自己的一份是空的, 不带变量: %s", got)
	}
	if got := names(m, 8); got != "PROXY_URL" {
		t.Fatalf("工作空间 8 跟随设置页: %s", got)
	}
	bad := "not a var"
	if err := m.Editor.SaveEnv(ctx, 7, &bad); !errors.Is(err, workspace.ErrInvalidEnvironment) {
		t.Fatalf("写错的要拒绝: %v", err)
	}
	if v, _ := m.Editor.Env(ctx, 7); v.Env == nil || *v.Env != own {
		t.Fatalf("原文 (连注释) 读回来, 写错的不落库: %+v", v)
	}
	if err := m.Editor.SaveEnv(ctx, 9, nil); err != nil {
		t.Fatal(err)
	}
	if got := names(m, 9); got != "PROXY_URL" {
		t.Fatalf("改回跟随后用设置页的: %s", got)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	if got := names(m2, 7) + "|" + names(m2, 9); got != "TOKEN|PROXY_URL" {
		t.Fatalf("重启后读回: %s", got)
	}
}

// 控制台的接口：读到工作空间的一份与设置页的一份（打开开关时回填用）；写错的 400 不落库；null 改回跟随；工作空间不存在 404。
func TestWorkspaceEnvEndpoints(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), func(_ context.Context, id int64) (bool, error) { return id == 7, nil })
	defer m.Close(ctx)
	req := moduleRequester(t, m)
	view := func(raw json.RawMessage) workspace.WorkspaceEnv {
		t.Helper()
		var v workspace.WorkspaceEnv
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		return v
	}
	if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
		s.Sandbox.Env = "PROXY_URL=http://gw:1"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s, _ := m.Settings()

	if code, data := req("GET", "/workspaces/7/env", nil); code != 200 || view(data).Env != nil || view(data).Global != s.Sandbox.Env {
		t.Fatalf("没有自己的一份时跟随设置页: %d %s", code, data)
	}
	if code, _ := req("PUT", "/workspaces/7/env", map[string]any{"env": "not a var"}); code != 400 {
		t.Fatalf("写错的要 400: %d", code)
	}
	if code, data := req("PUT", "/workspaces/7/env", map[string]any{"env": "TOKEN=x"}); code != 200 || view(data).Env == nil || *view(data).Env != "TOKEN=x" {
		t.Fatalf("存下自己的一份: %d %s", code, data)
	}
	if got := strings.Join(m.Workspaces.Env.Names(7), ","); got != "TOKEN" {
		t.Fatalf("存下后下一条命令就带它: %s", got)
	}
	if code, data := req("PUT", "/workspaces/7/env", map[string]any{"env": nil}); code != 200 || view(data).Env != nil {
		t.Fatalf("改回跟随: %d %s", code, data)
	}
	if code, _ := req("GET", "/workspaces/8/env", nil); code != 404 {
		t.Fatalf("工作空间不存在: %d", code)
	}
	if code, _ := req("PUT", "/workspaces/8/env", map[string]any{"env": "TOKEN=x"}); code != 404 {
		t.Fatalf("工作空间不存在时不落库: %d", code)
	}
}

// 工作空间的执行环境覆盖与须知：跟着环境覆盖整份存取（PUT 没传的项算 null），重启后读回；
// 三项都 null 时删掉整行，回到完全跟随。
func TestWorkspaceEnvironmentKeepsTheNote(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), func(_ context.Context, id int64) (bool, error) { return id == 7, nil })
	req := moduleRequester(t, m)
	view := func(raw json.RawMessage) string {
		t.Helper()
		var v struct {
			Environment map[string]*string `json:"environment"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		var out []string
		for _, k := range []string{"mode", "image", "prompt"} {
			p, ok := v.Environment[k]
			switch {
			case !ok:
				out = append(out, k+"=缺")
			case p == nil:
				out = append(out, k+"=null")
			default:
				out = append(out, k+"="+*p)
			}
		}
		return strings.Join(out, " ")
	}

	if code, data := req("GET", "/workspaces/7/environment", nil); code != 200 ||
		view(data) != "mode=null image=null prompt=null" {
		t.Fatalf("没有覆盖时三项都是 null: %d %s", code, data)
	}
	all := map[string]any{"mode": nil, "image": nil, "prompt": "先读 README"}
	if code, data := req("PUT", "/workspaces/7/environment", all); code != 200 ||
		view(data) != "mode=null image=null prompt=先读 README" || m.Workspaces.WorkspaceNote(7) != "先读 README" {
		t.Fatalf("存下须知: %d %s", code, data)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m = newModule(t, db, t.TempDir(), func(_ context.Context, id int64) (bool, error) { return id == 7, nil })
	defer m.Close(ctx)
	req = moduleRequester(t, m)
	if got := m.Workspaces.WorkspaceNote(7); got != "先读 README" {
		t.Fatalf("重启后读回须知: %q", got)
	}

	if code, data := req("PUT", "/workspaces/7/environment", map[string]any{"prompt": nil}); code != 200 ||
		view(data) != "mode=null image=null prompt=null" {
		t.Fatalf("整份覆盖, 没传的项算 null: %d %s", code, data)
	}
	if c, _, err := m.Store.WorkspaceConfig(ctx, 7); err != nil || c.Environment != (workspace.EnvironmentOverride{}) {
		t.Fatalf("三项都 null 时完全跟随: %+v %v", c, err)
	}
	if got := m.Workspaces.WorkspaceNote(7); got != "" {
		t.Fatalf("回到完全跟随, 没有须知: %q", got)
	}
}

// PATCH /settings 只改请求体里给的项：别的项与偏好不动（请求体里的 chosen 与 language 不认）；写错或不合规时 400，
// 现行设置与库里的都不变。
func TestPatchingSettingsChangesOnlyTheGivenFields(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	req := moduleRequester(t, m)
	if err := m.SetReplyLanguage(ctx, "en"); err != nil {
		t.Fatal(err)
	}
	want, _ := m.Settings()
	want.Session.MaxDepth = 4
	if code, data := req("PATCH", "/settings", map[string]any{"session": map[string]any{"max_depth": 4}, "language": "zh-CN",
		"chosen": map[string]any{"agent": map[string]any{"model": "m2"}}}); code != 200 {
		t.Fatalf("改一项: %d %s", code, data)
	}
	if cur, _ := m.Settings(); !reflect.DeepEqual(cur, want) {
		t.Fatalf("只改给的项\n得到 %+v\n期望 %+v", cur, want)
	}
	if p, err := m.Preferences(ctx); err != nil || p != (config.Preferences{ReplyLanguage: "en"}) {
		t.Fatalf("偏好不经运行设置改: %+v %v", p, err)
	}
	for _, body := range []any{
		map[string]any{"session": map[string]any{"max_depth": 0}, "shell": map[string]any{"max_running": 9}},
		map[string]any{"session": map[string]any{"max_depth": "deep"}},
		map[string]any{"session": map[string]any{"round_timeout": "soon"}},
		[]any{1},
	} {
		if code, data := req("PATCH", "/settings", body); code != 400 {
			t.Errorf("%v: %d %s", body, code, data)
		}
	}
	if cur, _ := m.Settings(); !reflect.DeepEqual(cur, want) {
		t.Fatalf("拒绝的请求不改现行设置: %+v", cur)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	if cur, _ := m2.Settings(); !reflect.DeepEqual(cur, want) {
		t.Fatalf("拒绝的请求不落库: %+v", cur)
	}
}

// 模型优先级在 settings.model.priority：只发它不动 model 组的其他项，反过来改别的项也不动它；空数组清空；响应里它始终是数组。
func TestPatchingPriorityLeavesTheRestOfTheModelGroup(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	defer m.Close(ctx)
	req := moduleRequester(t, m)
	_, def := m.Settings()
	patch := func(body any) (config.Settings, string) {
		t.Helper()
		code, data := req("PATCH", "/settings", body)
		if code != 200 {
			t.Fatalf("%v: %d %s", body, code, data)
		}
		var view struct {
			Settings struct {
				Model struct {
					Priority json.RawMessage `json:"priority"`
				} `json:"model"`
			} `json:"settings"`
		}
		if err := json.Unmarshal(data, &view); err != nil {
			t.Fatal(err)
		}
		cur, _ := m.Settings()
		return cur, string(view.Settings.Model.Priority)
	}
	if cur, shape := patch(map[string]any{"model": map[string]any{"max_retries": 3}}); shape != "[]" || cur.Model.MaxRetries != 3 {
		t.Fatalf("没设过时优先级是空数组: %s, %+v", shape, cur.Model)
	}
	cur, shape := patch(map[string]any{"model": map[string]any{"priority": []string{"2:b", "1:a"}}})
	if shape != `["2:b","1:a"]` || !reflect.DeepEqual(cur.Model, config.ModelSettings{
		MaxRetries: 3, RequestTimeout: def.Model.RequestTimeout, IdleTimeout: def.Model.IdleTimeout, Priority: []string{"2:b", "1:a"},
	}) {
		t.Fatalf("只发 model.priority: model 组的其他项不动: %s, %+v", shape, cur.Model)
	}
	if cur, shape := patch(map[string]any{"model": map[string]any{"max_retries": 4}}); shape != `["2:b","1:a"]` || cur.Model.MaxRetries != 4 {
		t.Fatalf("改别的项不动优先级: %s, %+v", shape, cur.Model)
	}
	if code, _ := req("PATCH", "/settings", map[string]any{"model": map[string]any{"priority": []string{"9:z"}}, "session": map[string]any{"max_depth": 0}}); code != 400 {
		t.Fatalf("不合规的请求要拒绝: %d", code)
	}
	if cur, _ := m.Settings(); !reflect.DeepEqual(cur.Model.Priority, []string{"2:b", "1:a"}) {
		t.Fatalf("拒绝的请求不改优先级: %v", cur.Model.Priority)
	}
	if cur, shape := patch(map[string]any{"model": map[string]any{"priority": []string{}}}); shape != "[]" || len(cur.Model.Priority) != 0 {
		t.Fatalf("空数组清空: %s, %+v", shape, cur.Model)
	}
}

// 同时改运行设置的不同项，记模型的选择与回复语言：各自改的都留在现行设置与库里，谁也不把别人的改动盖回去。
func TestConcurrentChangesToSettingsAndPreferencesAllPersist(t *testing.T) {
	db := openTestDB(t)
	ctx := context.Background()
	m := newModule(t, db, t.TempDir(), nil)
	req := moduleRequester(t, m)
	want, _ := m.Settings()
	want.Model.MaxRetries = 1
	want.Session.MaxDepth = 4
	want.Tool.Timeout = config.Duration(time.Minute)
	want.Shell.MaxRunning = 9
	want.Sandbox.IdleStop = config.Duration(time.Hour)
	patches := []map[string]any{
		{"model": map[string]any{"max_retries": 1}},
		{"session": map[string]any{"max_depth": 4}},
		{"tool": map[string]any{"timeout": "1m"}},
		{"shell": map[string]any{"max_running": 9}},
	}
	model, effort := "m2", "high"
	var wg sync.WaitGroup
	for _, p := range patches {
		wg.Go(func() {
			if code, data := req("PATCH", "/settings", p); code != 200 {
				t.Errorf("%v: %d %s", p, code, data)
			}
		})
	}
	wg.Go(func() {
		if err := m.UpdateSettings(ctx, func(s *config.Settings) error {
			s.Sandbox.IdleStop = config.Duration(time.Hour)
			return nil
		}); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if err := m.RememberChoice(ctx, config.ChoicePatch{Model: &model}); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if err := m.RememberChoice(ctx, config.ChoicePatch{Effort: &effort}); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() {
		if err := m.SetReplyLanguage(ctx, "zh-CN"); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()

	wantPrefs := config.Preferences{ReplyLanguage: "zh-CN", Choice: config.Choice{Model: "m2", Effort: "high"}}
	if cur, _ := m.Settings(); !reflect.DeepEqual(cur, want) {
		t.Fatalf("现行设置\n得到 %+v\n期望 %+v", cur, want)
	}
	if p, err := m.Preferences(ctx); err != nil || p != wantPrefs {
		t.Fatalf("偏好: %+v %v", p, err)
	}
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	m2 := newModule(t, db, t.TempDir(), nil)
	defer m2.Close(ctx)
	if cur, _ := m2.Settings(); !reflect.DeepEqual(cur, want) {
		t.Fatalf("库里的设置\n得到 %+v\n期望 %+v", cur, want)
	}
	if p, err := m2.Preferences(ctx); err != nil || p != wantPrefs || m2.replyLanguage != "zh-CN" {
		t.Fatalf("库里的偏好: %+v %q %v", p, m2.replyLanguage, err)
	}
}
