//go:build windows

package sandbox

import "strings"

const desktopPipe = "npipe:////./pipe/docker_engine"

// dockerHost 解析 Windows 命名管道 (缺省 Docker Desktop 默认管道) 或 Unix socket.
func dockerHost(socket string) (string, error) {
	if socket == "" {
		socket = desktopPipe
	}
	if strings.HasPrefix(socket, "npipe://") {
		return socket, nil
	}
	if strings.HasPrefix(socket, `\\.\pipe\`) {
		return "npipe://" + strings.ReplaceAll(socket, `\`, "/"), nil
	}
	return unixHost(socket)
}
