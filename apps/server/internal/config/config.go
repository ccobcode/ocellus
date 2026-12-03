// Package config 解析启动配置 (进程环境优先于安装根 .env), 读取后立即擦除全部配置环境变量.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joho/godotenv"
)

type Config struct {
	Home               string
	DatabaseURL        string
	PublicListenAddr   string
	BridgeListenAddr   string
	ConsoleURL         string
	WebDir             string
	AdminUsername      string
	AdminPassword      string
	AuthSecret         string
	AgentSecretKey     string
	WorkspaceNetwork   bool
	Developer          bool
	PluginsDirs        []string
	PluginWatch        bool
	DockerSocket       string
	ExpkitRulesDir     string
	ExpkitExportHost   string
	ExpkitExportDomain string
	Browser            Browser
	// NodesDir 存放各平台节点程序 (node.Releases).
	NodesDir string
}

// Browser 定义组织浏览器容器配置 (Idle 为无活跃会话时的容器回收超时).
type Browser struct {
	Dir           string
	MaxContainers int
	Idle          time.Duration
	NanoCPUs      int64
	MemoryBytes   int64
	PidsLimit     int64
	ShmBytes      int64
}

// vars 为后端读取的全部环境变量白名单, FromEnv 读取后立即 Unsetenv 擦除.
var vars = []string{
	"OCELLUS_HOME",
	"DATABASE_URL",
	"POSTGRES_HOST",
	"POSTGRES_PORT",
	"POSTGRES_USER",
	"POSTGRES_PASSWORD",
	"POSTGRES_DB",
	"PUBLIC_LISTEN_ADDR",
	"BRIDGE_LISTEN_ADDR",
	"OCELLUS_CONSOLE_URL",
	"ADMIN_USERNAME",
	"ADMIN_PASSWORD",
	"OCELLUS_AUTH_SECRET",
	"AGENT_SECRET_KEY",
	"AGENT_WORKSPACE_NETWORK",
	"OCELLUS_DEVELOPER",
	"OCELLUS_PLUGIN_WATCH",
	"DOCKER_SOCKET",
	"EXPKIT_EXPORT_HOST",
	"EXPKIT_EXPORT_DOMAIN",
	"BROWSER_MAX_CONTAINERS",
	"BROWSER_IDLE_SEC",
	"BROWSER_CPUS",
	"BROWSER_MEMORY_MB",
	"BROWSER_PIDS",
	"BROWSER_SHM_MB",
}

// FromEnv 从进程环境与安装根 .env 读取配置 (进程环境优先), 随后擦除这些环境变量.
func FromEnv() (Config, error) {
	root, err := installRoot()
	if err != nil {
		return Config{}, err
	}
	return load(root)
}

func load(root string) (Config, error) {
	file, err := godotenv.Read(filepath.Join(root, ".env"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Config{}, fmt.Errorf("read %s: %w", filepath.Join(root, ".env"), err)
	}
	env := make(map[string]string, len(vars))
	for _, k := range vars {
		if v, ok := os.LookupEnv(k); ok {
			env[k] = v
		} else {
			env[k] = file[k]
		}
		_ = os.Unsetenv(k)
	}
	return Parse(root, lookup(env))
}

func lookup(env map[string]string) func(string) string {
	return func(key string) string {
		if !slices.Contains(vars, key) {
			panic("config: " + key + " is not listed in vars")
		}
		return env[key]
	}
}

func installRoot() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "", fmt.Errorf("locate install root: %w", err)
	}
	return filepath.Dir(filepath.Dir(exe)), nil
}

func mountedPlugins(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if info, err := os.Stat(filepath.Join(dir, e.Name(), "plugin.json")); err == nil && !info.IsDir() {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

func resolveRuntimeDir(root, dir string) (string, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return filepath.Join(root, "runtime"), nil
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(dir, `~\`)) {
		user, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("OCELLUS_HOME: resolve user home directory: %w", err)
		}
		dir = filepath.Join(user, dir[1:])
	}
	return filepath.Abs(dir)
}

func Parse(root string, getenv func(string) string) (Config, error) {
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(getenv(key)); v != "" {
			return v
		}
		return fallback
	}

	dsn := strings.TrimSpace(getenv("DATABASE_URL"))
	if dsn == "" {
		host := get("POSTGRES_HOST", "127.0.0.1")
		port := get("POSTGRES_PORT", "15432")
		user := get("POSTGRES_USER", "ocellus")
		pass := strings.TrimSpace(getenv("POSTGRES_PASSWORD"))
		db := get("POSTGRES_DB", "ocellus")
		if pass == "" {
			return Config{}, errors.New("DATABASE_URL or POSTGRES_PASSWORD is required")
		}
		dsn = (&url.URL{
			Scheme:   "postgres",
			User:     url.UserPassword(user, pass),
			Host:     net.JoinHostPort(host, port),
			Path:     "/" + db,
			RawQuery: "sslmode=disable",
		}).String()
	}

	home, err := resolveRuntimeDir(root, getenv("OCELLUS_HOME"))
	if err != nil {
		return Config{}, err
	}

	browser, err := parseBrowser(root, getenv)
	if err != nil {
		return Config{}, err
	}

	cfg := Config{
		Home:               home,
		DatabaseURL:        dsn,
		PublicListenAddr:   get("PUBLIC_LISTEN_ADDR", "127.0.0.1:10600"),
		BridgeListenAddr:   get("BRIDGE_LISTEN_ADDR", "127.0.0.1:10680"),
		ConsoleURL:         strings.TrimSpace(getenv("OCELLUS_CONSOLE_URL")),
		WebDir:             filepath.Join(root, "web"),
		AdminUsername:      get("ADMIN_USERNAME", "admin"),
		AdminPassword:      strings.TrimSpace(getenv("ADMIN_PASSWORD")),
		AuthSecret:         strings.TrimSpace(getenv("OCELLUS_AUTH_SECRET")),
		AgentSecretKey:     strings.TrimSpace(getenv("AGENT_SECRET_KEY")),
		WorkspaceNetwork:   true,
		PluginsDirs:        mountedPlugins(filepath.Join(root, "plugins")),
		DockerSocket:       strings.TrimSpace(getenv("DOCKER_SOCKET")),
		ExpkitRulesDir:     filepath.Join(root, "expkit", "rules"),
		ExpkitExportHost:   get("EXPKIT_EXPORT_HOST", "127.0.0.1"),
		ExpkitExportDomain: strings.TrimSpace(getenv("EXPKIT_EXPORT_DOMAIN")),
		Browser:            browser,
		NodesDir:           filepath.Join(root, "bin", "nodes"),
	}

	for _, flag := range []struct {
		key string
		to  *bool
	}{
		{"OCELLUS_DEVELOPER", &cfg.Developer},
		{"OCELLUS_PLUGIN_WATCH", &cfg.PluginWatch},
		{"AGENT_WORKSPACE_NETWORK", &cfg.WorkspaceNetwork},
	} {
		if raw := strings.TrimSpace(getenv(flag.key)); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				return Config{}, fmt.Errorf("%s must be boolean, got %q", flag.key, raw)
			}
			*flag.to = v
		}
	}

	return cfg, nil
}

func parseBrowser(root string, getenv func(string) string) (Browser, error) {
	num := func(key string, def float64) (float64, error) {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return def, nil
		}
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || v <= 0 {
			return 0, fmt.Errorf("%s must be a positive number, got %q", key, raw)
		}
		return v, nil
	}
	var vals [6]float64
	for i, kv := range []struct {
		key string
		def float64
	}{
		{"BROWSER_MAX_CONTAINERS", 4},
		{"BROWSER_IDLE_SEC", 300},
		{"BROWSER_CPUS", 2},
		{"BROWSER_MEMORY_MB", 2048},
		{"BROWSER_PIDS", 1024},
		{"BROWSER_SHM_MB", 512},
	} {
		v, err := num(kv.key, kv.def)
		if err != nil {
			return Browser{}, err
		}
		vals[i] = v
	}
	return Browser{
		Dir:           filepath.Join(root, "browser"),
		MaxContainers: int(vals[0]),
		Idle:          time.Duration(vals[1] * float64(time.Second)),
		NanoCPUs:      int64(vals[2] * 1e9),
		MemoryBytes:   int64(vals[3]) << 20,
		PidsLimit:     int64(vals[4]),
		ShmBytes:      int64(vals[5]) << 20,
	}, nil
}
