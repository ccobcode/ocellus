//go:build !unix

package main

import "errors"

func daemonize(string, []string, string, string) (int, error) {
	return 0, errors.New("-d runs on Linux and macOS; run ocellus-node in the foreground under a service manager instead")
}
