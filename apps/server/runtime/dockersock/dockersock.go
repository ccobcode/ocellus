// Package dockersock 解析本机 Docker Engine 的 Unix socket，并定义容器的 TUN 设备配置，供 internal/docker 与沙箱共用。
package dockersock

import (
	"os"
	"path/filepath"
	"strings"
)

// Resolve 返回本机 Docker Engine 的 socket 路径。configured 非空时去除 unix:// 前缀直接返回；
// 留空时按 DOCKER_HOST（仅 unix://），/var/run/docker.sock，~/.docker/run/docker.sock 顺序返回首个存在路径，均不存在时返回首个候选。
func Resolve(configured string) string {
	if s := strings.TrimPrefix(strings.TrimSpace(configured), "unix://"); s != "" {
		return s
	}
	home, _ := os.UserHomeDir()
	return firstExisting(candidates(os.Getenv("DOCKER_HOST"), home))
}

func candidates(dockerHost, home string) []string {
	var out []string
	if s, ok := strings.CutPrefix(strings.TrimSpace(dockerHost), "unix://"); ok && s != "" {
		out = append(out, s)
	}
	out = append(out, "/var/run/docker.sock")
	if home != "" {
		out = append(out, filepath.Join(home, ".docker", "run", "docker.sock"))
	}
	return out
}

func firstExisting(paths []string) string {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return paths[0]
}
