// Package procenv 为第三方进程 (插件边车与 stdio MCP 服务器) 提供白名单环境与进程组回收.
// 用户命令, 终端, git 与检查点直接继承宿主环境 (Ocellus 自身变量在启动时已清除, 见 internal/config).
package procenv

import (
	"os"
	"slices"
)

// inherited 是第三方进程从宿主继承的环境变量白名单 (含路径, 终端, 语言时区, 证书, Docker 连接及 Windows 对应项).
var inherited = []string{
	"PATH", "HOME", "USER", "LOGNAME", "SHELL", "TERM", "LANG", "LC_ALL", "LC_CTYPE", "TZ", "TMPDIR", "TMP",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
	"DOCKER_HOST", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY",
	"APPDATA", "COMSPEC", "HOMEDRIVE", "HOMEPATH", "LOCALAPPDATA", "PATHEXT", "PROCESSOR_ARCHITECTURE", "PROGRAMFILES", "SYSTEMDRIVE",
	"SYSTEMROOT", "TEMP", "USERNAME", "USERPROFILE", "WINDIR",
}

// Inherited 组装白名单内存在的宿主变量与 extra (同名以 extra 为准), 按字典序返回.
func Inherited(extra map[string]string) []string {
	var out []string
	for _, k := range inherited {
		if _, given := extra[k]; given {
			continue
		}
		if v, ok := os.LookupEnv(k); ok {
			out = append(out, k+"="+v)
		}
	}
	for k, v := range extra {
		out = append(out, k+"="+v)
	}
	slices.Sort(out)
	return out
}
