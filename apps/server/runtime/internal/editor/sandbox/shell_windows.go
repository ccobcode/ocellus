//go:build windows

package sandbox

import (
	"errors"
	"os/exec"
)

func localShell() (string, error) {
	if p, err := exec.LookPath("bash"); err == nil {
		return p, nil
	}
	return "", errors.New("local mode on Windows needs bash: install Git for Windows (it comes with Git Bash) and put bash.exe on PATH, or switch to docker mode in the execution environment settings")
}
