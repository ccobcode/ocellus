package config

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseBuildsDatabaseURLAndDefaults(t *testing.T) {
	root := t.TempDir()
	env := map[string]string{
		"POSTGRES_PASSWORD": "secret",
		"OCELLUS_DEVELOPER": "1",
	}
	cfg, err := Parse(root, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	wantDSN := "postgres://ocellus:secret@127.0.0.1:15432/ocellus?sslmode=disable"
	if cfg.DatabaseURL != wantDSN {
		t.Fatalf("DatabaseURL = %q, want %q", cfg.DatabaseURL, wantDSN)
	}
	if cfg.NodesDir != filepath.Join(root, "bin", "nodes") || cfg.Home != filepath.Join(root, "runtime") || cfg.WebDir != filepath.Join(root, "web") || cfg.ExpkitRulesDir != filepath.Join(root, "expkit", "rules") || len(cfg.PluginsDirs) != 0 {
		t.Fatalf("unexpected install layout: %+v", cfg)
	}
	if cfg.PublicListenAddr != "127.0.0.1:10600" || !cfg.Developer || !cfg.WorkspaceNetwork {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestParseHomeOverride(t *testing.T) {
	homeDir := t.TempDir()
	env := map[string]string{"OCELLUS_HOME": homeDir, "POSTGRES_PASSWORD": "secret"}
	cfg, err := Parse(t.TempDir(), func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	if want, _ := filepath.Abs(homeDir); cfg.Home != want {
		t.Fatalf("Home = %q, want %q", cfg.Home, want)
	}
}

func TestParseMountsEveryPluginUnderRoot(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"plugins/motive", "plugins/alpha", "plugins/.motive-tmp", "plugins/empty"} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"plugins/motive", "plugins/alpha", "plugins/.motive-tmp"} {
		if err := os.WriteFile(filepath.Join(root, dir, "plugin.json"), []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := Parse(root, func(k string) string { return map[string]string{"POSTGRES_PASSWORD": "secret"}[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	want := []string{filepath.Join(root, "plugins", "alpha"), filepath.Join(root, "plugins", "motive")}
	if !slices.Equal(cfg.PluginsDirs, want) {
		t.Fatalf("PluginsDirs = %v, want %v", cfg.PluginsDirs, want)
	}
}

func TestParseEscapesDatabaseURLParts(t *testing.T) {
	env := map[string]string{
		"POSTGRES_HOST":     "::1",
		"POSTGRES_PASSWORD": "p@ss/w#rd%",
	}
	cfg, err := Parse(t.TempDir(), func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	u, err := url.Parse(cfg.DatabaseURL)
	if err != nil {
		t.Fatalf("DatabaseURL %q does not parse: %v", cfg.DatabaseURL, err)
	}
	if pass, _ := u.User.Password(); pass != "p@ss/w#rd%" || u.Hostname() != "::1" || u.Port() != "15432" || u.Path != "/ocellus" {
		t.Fatalf("DatabaseURL %q round-trips to password %q host %q port %q path %q", cfg.DatabaseURL, pass, u.Hostname(), u.Port(), u.Path)
	}
}

func TestParseRequiresDatabaseResources(t *testing.T) {
	if _, err := Parse(t.TempDir(), func(string) string { return "" }); err == nil {
		t.Fatal("expected error when both DATABASE_URL and POSTGRES_PASSWORD are empty")
	}
}

func TestLoadPrefersProcessEnvOverDotEnvAndErasesBoth(t *testing.T) {
	root := t.TempDir()
	dotenv := "POSTGRES_PASSWORD=from-file\nPUBLIC_LISTEN_ADDR=127.0.0.1:1\nADMIN_USERNAME=file-admin\n"
	if err := os.WriteFile(filepath.Join(root, ".env"), []byte(dotenv), 0o600); err != nil {
		t.Fatal(err)
	}
	clearVars(t)
	t.Setenv("PUBLIC_LISTEN_ADDR", "127.0.0.1:2")
	t.Setenv("ADMIN_USERNAME", "")
	cfg, err := load(root)
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	if cfg.PublicListenAddr != "127.0.0.1:2" || cfg.AdminUsername != "admin" || cfg.DatabaseURL != "postgres://ocellus:from-file@127.0.0.1:15432/ocellus?sslmode=disable" {
		t.Fatalf("unexpected precedence: %+v", cfg)
	}
	for _, k := range []string{"POSTGRES_PASSWORD", "PUBLIC_LISTEN_ADDR", "ADMIN_USERNAME"} {
		if _, ok := os.LookupEnv(k); ok {
			t.Fatalf("%s left in the process environment", k)
		}
	}
}

func TestLoadWithoutDotEnv(t *testing.T) {
	clearVars(t)
	t.Setenv("POSTGRES_PASSWORD", "secret")
	if _, err := load(t.TempDir()); err != nil {
		t.Fatalf("load without .env failed: %v", err)
	}
}

// 组织浏览器容器的配置没给时取缺省, 给了就按给的; 不是正数的值是配置错误.
func TestParseBrowserContainers(t *testing.T) {
	root := t.TempDir()
	env := map[string]string{"POSTGRES_PASSWORD": "secret"}
	cfg, err := Parse(root, func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("Parse failed: %v", err)
	}
	want := Browser{Dir: filepath.Join(root, "browser"), MaxContainers: 4, Idle: 300 * time.Second, NanoCPUs: 2e9, MemoryBytes: 2048 << 20, PidsLimit: 1024, ShmBytes: 512 << 20}
	if cfg.Browser != want {
		t.Fatalf("default browser config = %+v, want %+v", cfg.Browser, want)
	}
	env["BROWSER_MAX_CONTAINERS"], env["BROWSER_CPUS"], env["BROWSER_MEMORY_MB"] = "8", "1.5", "4096"
	if cfg, err = Parse(root, func(k string) string { return env[k] }); err != nil || cfg.Browser.MaxContainers != 8 || cfg.Browser.NanoCPUs != 15e8 || cfg.Browser.MemoryBytes != 4096<<20 {
		t.Fatalf("browser config = %+v, %v", cfg.Browser, err)
	}
	env["BROWSER_PIDS"] = "0"
	if _, err := Parse(root, func(k string) string { return env[k] }); err == nil || !strings.Contains(err.Error(), "BROWSER_PIDS") {
		t.Fatalf("BROWSER_PIDS=0: err = %v", err)
	}
}

// clearVars 在测试期间清掉全部配置变量, 测试结束后还原.
func clearVars(t *testing.T) {
	for _, k := range vars {
		t.Setenv(k, "")
		_ = os.Unsetenv(k)
	}
}
