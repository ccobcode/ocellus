package dockersock

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestConfiguredSocketWins(t *testing.T) {
	t.Setenv("DOCKER_HOST", "unix://"+existing(t))
	for configured, want := range map[string]string{
		"/missing/docker.sock":         "/missing/docker.sock",
		" unix:///missing/docker.sock": "/missing/docker.sock",
	} {
		if got := Resolve(configured); got != want {
			t.Errorf("Resolve(%q) = %s, want %s", configured, got, want)
		}
	}
}

func TestDiscoveryOrder(t *testing.T) {
	for _, tc := range []struct {
		name, dockerHost, home string
		want                   []string
	}{
		{"DOCKER_HOST, system, Docker Desktop", "unix:///run/user/1000/docker.sock", "/home/u",
			[]string{"/run/user/1000/docker.sock", "/var/run/docker.sock", "/home/u/.docker/run/docker.sock"}},
		{"non-unix DOCKER_HOST is ignored", "tcp://10.0.0.1:2375", "/home/u", []string{"/var/run/docker.sock", "/home/u/.docker/run/docker.sock"}},
		{"no home directory", "", "", []string{"/var/run/docker.sock"}},
	} {
		if got := candidates(tc.dockerHost, tc.home); !slices.Equal(got, tc.want) {
			t.Errorf("%s: candidates = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFirstExistingCandidateWins(t *testing.T) {
	missing, a, b := filepath.Join(t.TempDir(), "missing.sock"), existing(t), existing(t)
	if got := firstExisting([]string{missing, a, b}); got != a {
		t.Errorf("firstExisting skips a missing path: got %s, want %s", got, a)
	}
	if got := firstExisting([]string{missing, missing + ".2"}); got != missing {
		t.Errorf("firstExisting falls back to the first candidate: got %s, want %s", got, missing)
	}
	t.Setenv("DOCKER_HOST", "unix://"+b)
	if got := Resolve(""); got != b {
		t.Errorf("Resolve with a blank configuration = %s, want DOCKER_HOST's %s", got, b)
	}
}

func existing(t *testing.T) string {
	p := filepath.Join(t.TempDir(), "docker.sock")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}
