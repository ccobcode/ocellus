//go:build unix

package sandbox

import "os/exec"

func localShell() (string, error) {
	if _, err := exec.LookPath("bash"); err == nil {
		return "bash", nil
	}
	return "sh", nil
}
