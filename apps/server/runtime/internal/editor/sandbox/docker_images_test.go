//go:build unix

package sandbox

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
)

// 镜像列表走沙箱同一个 Engine API (协商到 Engine 的版本), 只列有标签的, 去重排序; socket 不在时报错.
func TestDockerImages(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1.43/images/json", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `[{"RepoTags":["z:latest","a:1"]},{"RepoTags":["<none>:<none>","a:1"]},{"RepoTags":null}]`)
	})
	socket := fakeEngine(t, mux)

	images, err := DockerImages(t.Context(), "unix://"+socket)
	if err != nil || !slices.Equal(images, []string{"a:1", "z:latest"}) {
		t.Fatalf("tagged images: %v, %v", images, err)
	}
	if _, err := DockerImages(t.Context(), socket+".missing"); err == nil {
		t.Fatal("missing socket accepted")
	}
}

// 本地没有的镜像照 Docker 的规则拉取: 短名补全 docker.io/library 与 latest, 按 digest 钉住的拉那个 digest; 拉取流里的错误报出来.
func TestDockerPullsMissingImagesByNormalizedReference(t *testing.T) {
	const digest = "sha256:4bcff63911fcb4448bd4fdacec207030997caf25e9bea4045fa6c8c44de311d1"
	// 镜像名 → 该发出的拉取 (fromImage 与 tag)
	cases := map[string]string{
		"alpine":                 "docker.io/library/alpine latest",
		"alpine@" + digest:       "docker.io/library/alpine " + digest,
		"ghcr.io/acme/tools:1.2": "ghcr.io/acme/tools 1.2",
	}
	var mu sync.Mutex
	pulled := map[string]bool{}
	var pulls []string
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1.43/images/{ref...}", func(w http.ResponseWriter, r *http.Request) {
		ref := strings.TrimSuffix(r.PathValue("ref"), "/json")
		mu.Lock()
		defer mu.Unlock()
		if !pulled[cases[ref]] {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = fmt.Fprintf(w, `{"message":"No such image: %s"}`, ref)
			return
		}
		_, _ = fmt.Fprintf(w, `{"Id":"sha256:id-of-%s"}`, ref)
	})
	mux.HandleFunc("POST /v1.43/images/create", func(w http.ResponseWriter, r *http.Request) {
		from, tag := r.URL.Query().Get("fromImage"), r.URL.Query().Get("tag")
		if strings.HasSuffix(from, "/missing") {
			_, _ = fmt.Fprint(w, `{"status":"Pulling"}`+"\n"+`{"errorDetail":{"message":"manifest unknown"},"error":"manifest unknown"}`+"\n")
			return
		}
		mu.Lock()
		pulls = append(pulls, from+" "+tag)
		pulled[from+" "+tag] = true
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{"status":"Pulling"}`+"\n"+`{"status":"Downloaded"}`+"\n")
	})
	api, err := newDockerAPI(fakeEngine(t, mux))
	if err != nil {
		t.Fatal(err)
	}
	defer api.Close()

	for image, want := range cases {
		mu.Lock()
		pulls = nil
		mu.Unlock()
		id, err := api.ensureImage(t.Context(), image)
		mu.Lock()
		got := pulls
		mu.Unlock()
		if err != nil || id != "sha256:id-of-"+image || !slices.Equal(got, []string{want}) {
			t.Fatalf("%s: id=%q err=%v pulls=%v, want pull %q", image, id, err, got, want)
		}
	}
	if _, err := api.ensureImage(t.Context(), "missing"); err == nil || !strings.Contains(err.Error(), "pull image missing") || !strings.Contains(err.Error(), "manifest unknown") {
		t.Fatalf("拉取失败要报出来: %v", err)
	}
}
