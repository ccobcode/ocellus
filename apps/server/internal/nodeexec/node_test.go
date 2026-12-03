package nodeexec

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/scanner"
)

func TestInstanceIDPersistsPerStateDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ocellus-node")
	first, err := InstanceID(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(first) {
		t.Fatalf("instance id %q is not 32 hex digits", first)
	}
	again, err := InstanceID(dir)
	if err != nil || again != first {
		t.Fatalf("second start read %q, %v; want the saved %q", again, err, first)
	}
	info, err := os.Stat(filepath.Join(dir, instanceFile))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("instance file = %v, %v; want mode 0600", info, err)
	}
	if dirInfo, _ := os.Stat(dir); dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("state directory mode = %v, want 0700", dirInfo.Mode().Perm())
	}

	// Another machine (another state directory) with the same hostname gets its own id.
	other, err := InstanceID(t.TempDir())
	if err != nil || other == first {
		t.Fatalf("another state directory got %q, %v; want a different id", other, err)
	}

	// A damaged file is replaced with a fresh id that sticks.
	if err := os.WriteFile(filepath.Join(dir, instanceFile), []byte("not an id\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh, err := InstanceID(dir)
	if err != nil || fresh == first || !regexp.MustCompile(`^[0-9a-f]{32}$`).MatchString(fresh) {
		t.Fatalf("damaged file gave %q, %v; want a new valid id", fresh, err)
	}
	if kept, _ := InstanceID(dir); kept != fresh {
		t.Fatalf("the new id %q was not saved (read %q)", fresh, kept)
	}
}

func TestConfigRequiresGatewayAndToken(t *testing.T) {
	base := Config{Gateway: "https://ocellus.example.com/base/", Token: "ocn_1_x", Capacity: 2, PortConcurrency: 384, StateDir: t.TempDir()}
	ok := base
	if err := ok.normalize(); err != nil {
		t.Fatal(err)
	}
	if ok.Name == "" || len(ok.Ports) != 65535 || ok.Logger == nil {
		t.Fatalf("normalized config = %+v, want the hostname, all ports and a logger", ok)
	}
	for _, bad := range []func(*Config){
		func(c *Config) { c.Gateway = "ocellus.example.com" },
		func(c *Config) { c.Gateway = "ftp://ocellus.example.com" },
		func(c *Config) { c.Token = " " },
		func(c *Config) { c.Capacity = 0 },
		func(c *Config) { c.PortConcurrency = 5000 },
	} {
		c := base
		bad(&c)
		if err := c.normalize(); err == nil {
			t.Errorf("config %+v accepted, want an error", c)
		}
	}
}

func TestTargetNamesTheTask(t *testing.T) {
	for _, tc := range []struct {
		p    nodeapi.Payload
		want string
	}{
		{nodeapi.Payload{Domain: "example.com"}, "example.com"},
		{nodeapi.Payload{Domain: "example.com", Port: 8443}, "example.com:8443"},
		{nodeapi.Payload{IP: "192.0.2.7"}, "192.0.2.7"},
		{nodeapi.Payload{IP: "192.0.2.7", Ports: []int{80, 443}}, "192.0.2.7:80,443"},
	} {
		if got := target(tc.p); got != tc.want {
			t.Errorf("target(%+v) = %q, want %q", tc.p, got, tc.want)
		}
	}
}

func TestBatcherCutsBatchesByCountAndSize(t *testing.T) {
	b := &batcher{full: make(chan struct{}, 1)}
	b.addHost("192.0.2.7", nodeapi.MethodDNS, "a")
	b.addHost("192.0.2.7", nodeapi.MethodDNS, "a")
	for i := range batchCount + 5 {
		b.add(scanner.Observation{IP: "192.0.2.7", Port: i + 1})
	}
	select {
	case <-b.full:
	default:
		t.Fatal("a full batch did not signal the flusher")
	}
	if got := b.pending(); got != 2 {
		t.Fatalf("pending batches = %d, want 2", got)
	}
	first, hosts := b.take()
	if len(first) != batchCount || len(hosts) != 1 || b.pending() != 1 {
		t.Fatalf("first batch has %d observations, %d hosts, %d batches left; want %d, 1 and 1", len(first), len(hosts), b.pending(), batchCount)
	}
	b.putBack(first, hosts)
	if b.pending() != 2 || b.total() != batchCount+5 {
		t.Fatalf("after putting the batch back: %d batches, %d total", b.pending(), b.total())
	}

	big := &batcher{full: make(chan struct{}, 1)}
	body := strings.Repeat("x", batchBytes/3)
	for i := range 4 {
		big.add(scanner.Observation{IP: "192.0.2.7", Port: i + 1, HTTPBody: body})
	}
	obs, _ := big.take()
	if n := len(obs); n != 2 {
		t.Fatalf("a size-bound batch took %d observations, want 2 (under %d bytes)", n, batchBytes)
	}
}
