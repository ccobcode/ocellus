package docker

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func stdFrame(stream byte, payload string) []byte {
	hdr := make([]byte, 8+len(payload))
	hdr[0] = stream
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	copy(hdr[8:], payload)
	return hdr
}

func TestLocalImagesAndCleanupByLabel(t *testing.T) {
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

	var removed []string
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /images/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"sha256:111","RepoTags":["ocellus-sandbox:latest","docker.io/library/python:3.12"]}]`))
	})
	mux.HandleFunc("GET /images/{ref}/json", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("ref") == "ocellus-sandbox:latest" {
			_, _ = w.Write([]byte(`{"Id":"sha256:111"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"No such image"}`))
	})
	mux.HandleFunc("GET /containers/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"Id":"orphan-1"},{"Id":"orphan-2"}]`))
	})
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, r *http.Request) {
		removed = append(removed, r.PathValue("id"))
		w.WriteHeader(http.StatusNoContent)
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cli := NewClient(sock)
	ctx := context.Background()

	tags, err := cli.LocalImageTags(ctx)
	if err != nil {
		t.Fatalf("LocalImageTags: %v", err)
	}
	if !tags["ocellus-sandbox:latest"] || !tags["python:3.12"] {
		t.Fatalf("unexpected tags: %+v", tags)
	}
	has, err := cli.HasImage(ctx, "ocellus-sandbox:latest")
	if err != nil || !has {
		t.Fatalf("HasImage existing = %v, %v", has, err)
	}
	has, err = cli.HasImage(ctx, "missing:1.0")
	if err != nil || has {
		t.Fatalf("HasImage missing = %v, %v", has, err)
	}
	n, err := cli.CleanupByLabel(ctx, map[string]string{"ocellus.role": "expkit"})
	if err != nil || n != 2 || len(removed) != 2 {
		t.Fatalf("CleanupByLabel = %d, %v, removed=%v", n, err, removed)
	}
}

func TestRunOnceStreamsOutputAndCleansUpContainer(t *testing.T) {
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

	var (
		mu             sync.Mutex
		createdNetwork bool
		createPayload  map[string]any
		stdinSeen      string
		removedID      string
		started        = make(chan struct{})
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /images/{ref}/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Id":"sha256:abc"}`))
	})
	mux.HandleFunc("GET /networks/{name}", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"message":"network not found"}`))
	})
	mux.HandleFunc("POST /networks/create", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		createdNetwork = true
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"net-1"}`))
	})
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		createPayload = body
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"ctr-123"}`))
	})
	mux.HandleFunc("POST /containers/{id}/attach", func(w http.ResponseWriter, _ *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "no hijack", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		<-started
		data, _ := io.ReadAll(rw)
		mu.Lock()
		stdinSeen = string(data)
		mu.Unlock()
		_, _ = conn.Write(stdFrame(1, "hello stdout\n"))
		_, _ = conn.Write(stdFrame(2, "hello stderr\n"))
	})
	mux.HandleFunc("POST /containers/{id}/start", func(w http.ResponseWriter, _ *http.Request) {
		close(started)
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /containers/{id}/wait", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"StatusCode":2}`))
	})
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		removedID = r.PathValue("id")
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	var out bytes.Buffer
	res, err := NewClient(sock).RunOnce(context.Background(), RunSpec{
		Name:        "ocellus-expkit-test",
		Image:       "ocellus-sandbox:latest",
		Entrypoint:  []string{"python3", "/rule/main.py"},
		WorkingDir:  "/rule",
		Binds:       []BindMount{{Source: "/tmp/rule", Target: "/rule", ReadOnly: true}},
		Ports:       []PortMapping{{Protocol: "tcp", HostPort: 50001, ContainerPort: 50001}},
		Stdin:       []byte(`{"target":"https://example.com"}` + "\n"),
		Labels:      map[string]string{"ocellus.role": "expkit"},
		Network:     "ocellus-sandbox",
		NetworkRole: "expkit",
		Timeout:     5 * time.Second,
	}, func(chunk []byte) {
		out.Write(chunk)
	})
	if err != nil {
		t.Fatalf("RunOnce: %v", err)
	}
	if res.ExitCode != 2 {
		t.Fatalf("ExitCode = %d, want 2", res.ExitCode)
	}
	if out.String() != "hello stdout\nhello stderr\n" {
		t.Fatalf("output = %q", out.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if !createdNetwork {
		t.Fatal("expected isolated network to be created")
	}
	if removedID != "ctr-123" {
		t.Fatalf("removedID = %q, want ctr-123", removedID)
	}
	if strings.TrimSpace(stdinSeen) != `{"target":"https://example.com"}` {
		t.Fatalf("stdinSeen = %q", stdinSeen)
	}
	hostCfg, _ := createPayload["HostConfig"].(map[string]any)
	if hostCfg["NetworkMode"] != "ocellus-sandbox" {
		t.Fatalf("HostConfig.NetworkMode = %v", hostCfg["NetworkMode"])
	}
	extraHosts, _ := hostCfg["ExtraHosts"].([]any)
	if len(extraHosts) < 2 || extraHosts[0] != "host.docker.internal:127.0.0.1" {
		t.Fatalf("HostConfig.ExtraHosts = %v, want host.docker.internal masked", extraHosts)
	}
}

func TestEnsureIsolatedNetworkVerifiesICCAndRecreatesEmpty(t *testing.T) {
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

	var (
		mu             sync.Mutex
		networkJSON    string
		removedNetwork bool
		createdNetwork bool
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /images/{ref}/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Id":"sha256:abc"}`))
	})
	mux.HandleFunc("GET /networks/{name}", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		body := networkJSON
		mu.Unlock()
		_, _ = w.Write([]byte(body))
	})
	mux.HandleFunc("DELETE /networks/{name}", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		removedNetwork = true
		mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /networks/create", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		createdNetwork = true
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"net-new"}`))
	})
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"message":"stop after network prep"}`))
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cli := NewClient(sock)
	spec := RunSpec{Image: "ocellus-sandbox:latest", Entrypoint: []string{"/rule/run"}, Network: "ocellus-sandbox", NetworkRole: "expkit"}

	// Case 1: misconfigured network with active container -> must reject before creating container.
	mu.Lock()
	networkJSON = `{"Name":"ocellus-sandbox","Driver":"bridge","Options":{},"Containers":{"c1":{"Name":"other"}}}`
	mu.Unlock()
	if _, err := cli.RunOnce(context.Background(), spec, nil); err == nil || !strings.Contains(err.Error(), "enable_icc=false") {
		t.Fatalf("active misconfigured network err = %v, want enable_icc=false error", err)
	}

	// Case 2: empty misconfigured network -> must delete and recreate before proceeding.
	mu.Lock()
	networkJSON = `{"Name":"ocellus-sandbox","Driver":"bridge","Options":{},"Containers":{}}`
	removedNetwork = false
	createdNetwork = false
	mu.Unlock()
	_, _ = cli.RunOnce(context.Background(), spec, nil)
	mu.Lock()
	defer mu.Unlock()
	if !removedNetwork || !createdNetwork {
		t.Fatalf("expected empty misconfigured network to be recreated: removed=%v created=%v", removedNetwork, createdNetwork)
	}
}

func TestRunOnceReturnsImageNotFoundAndTimeout(t *testing.T) {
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

	var removed bool
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	})
	mux.HandleFunc("GET /images/{ref}/json", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("ref") == "missing:1.0" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"message":"No such image"}`))
			return
		}
		_, _ = w.Write([]byte(`{"Id":"sha256:slow"}`))
	})
	mux.HandleFunc("POST /containers/create", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"Id":"ctr-slow"}`))
	})
	mux.HandleFunc("POST /containers/{id}/attach", func(w http.ResponseWriter, _ *http.Request) {
		hj := w.(http.Hijacker)
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 101 UPGRADED\r\nContent-Type: application/vnd.docker.raw-stream\r\nConnection: Upgrade\r\nUpgrade: tcp\r\n\r\n")
		_ = rw.Flush()
		time.Sleep(2 * time.Second)
	})
	mux.HandleFunc("POST /containers/{id}/start", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /containers/{id}", func(w http.ResponseWriter, _ *http.Request) {
		removed = true
		w.WriteHeader(http.StatusNoContent)
	})

	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.URL.Path = apiVersionPrefix.ReplaceAllString(r.URL.Path, "")
		mux.ServeHTTP(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	cli := NewClient(sock)
	if _, err := cli.RunOnce(context.Background(), RunSpec{Image: "missing:1.0", Entrypoint: []string{"/rule/run"}}, nil); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("missing image err = %v, want ErrImageNotFound", err)
	}
	if _, err := cli.RunOnce(context.Background(), RunSpec{Image: "slow:1.0", Entrypoint: []string{"/rule/run"}, Timeout: 100 * time.Millisecond}, nil); !errors.Is(err, ErrTimeout) {
		t.Fatalf("timeout err = %v, want ErrTimeout", err)
	}
	if !removed {
		t.Fatal("expected timed-out container to be force-removed")
	}
}

func TestResolveSocketPrefersEnvThenResolver(t *testing.T) {
	cli := NewClient("")
	cli.SetSocketResolver(func() string { return "unix:///tmp/from-settings.sock" })
	if got := cli.resolveSocket(); got != "/tmp/from-settings.sock" {
		t.Fatalf("resolveSocket() = %q, want /tmp/from-settings.sock", got)
	}

	explicit := NewClient("/tmp/from-env.sock")
	explicit.SetSocketResolver(func() string { return "/tmp/from-settings.sock" })
	if got := explicit.resolveSocket(); got != "/tmp/from-env.sock" {
		t.Fatalf("explicit resolveSocket() = %q, want /tmp/from-env.sock", got)
	}
}
