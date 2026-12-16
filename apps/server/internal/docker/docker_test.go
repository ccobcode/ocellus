package docker

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
)

// apiVersionPrefix 是客户端协商版本后加在路径前面的 /v1.NN.
var apiVersionPrefix = regexp.MustCompile(`^/v[0-9.]+`)

func TestSnapshotPullAndRemoveOverUnixSocket(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dkr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)

	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var pulled, deleted string
	var pings atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		pings.Add(1)
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /version", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Version":"27.5.1","Os":"linux","Arch":"arm64"}`))
	})
	mux.HandleFunc("GET /images/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"sha256:abcdef0123456789","RepoTags":["ocellus-sandbox:latest"],"Size":41943040,"Created":1700000000,"Containers":1}]`))
	})
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"1234567890abcdef","Names":["/ocellus-expkit-1"],"Image":"ocellus-sandbox:latest","State":"running","Status":"Up 2 minutes","Created":1700000010}]`))
	})
	mux.HandleFunc("POST /images/create", func(w http.ResponseWriter, r *http.Request) {
		pulled = r.URL.Query().Get("fromImage") + ":" + r.URL.Query().Get("tag")
		_, _ = w.Write([]byte("{\"status\":\"Pulling\"}\n{\"status\":\"Downloaded\"}\n"))
	})
	mux.HandleFunc("DELETE /images/", func(w http.ResponseWriter, r *http.Request) {
		deleted = strings.TrimPrefix(r.URL.Path, "/images/")
		_, _ = w.Write([]byte(`[{"Untagged":"ocellus-sandbox:latest"}]`))
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cli := NewClient(sock)
	ctx := context.Background()

	snap := cli.Snapshot(ctx)
	if !snap.Status.Available || snap.Status.ServerVersion != "27.5.1" || len(snap.Images) != 1 || snap.Status.ContainersRunning != 1 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	if err := cli.Pull(ctx, "alpine"); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if pulled != "docker.io/library/alpine:latest" {
		t.Fatalf("pulled = %q, want docker.io/library/alpine:latest", pulled)
	}
	if err := cli.RemoveImage(ctx, "abcdef012345", false); err != nil {
		t.Fatalf("RemoveImage failed: %v", err)
	}
	if deleted != "abcdef012345" {
		t.Fatalf("deleted = %q, want abcdef012345", deleted)
	}
	// The operations share one Engine client, which negotiates the API version once.
	if n := pings.Load(); n != 1 {
		t.Fatalf("the client negotiated %d times, want once", n)
	}
}

func TestPullReportsStreamError(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "dkr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/_ping") {
			w.Header().Set("Api-Version", "1.47")
			return
		}
		_, _ = w.Write([]byte("{\"status\":\"Pulling\"}\n{\"errorDetail\":{\"message\":\"manifest unknown\"},\"error\":\"manifest unknown\"}\n"))
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	err = NewClient(sock).Pull(context.Background(), "alpine:nope")
	if err == nil || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("Pull error = %v, want the stream error", err)
	}
}
