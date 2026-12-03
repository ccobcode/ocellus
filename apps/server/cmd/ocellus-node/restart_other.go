//go:build !unix

package main

import "errors"

func restart(string, []string, string) error {
	return errors.New("ocellus-node updates itself on Linux and macOS; start the new version by hand")
}
