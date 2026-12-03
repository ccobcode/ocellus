//go:build unix

package sandbox

func dockerHost(socket string) (string, error) {
	return unixHost(socket)
}
