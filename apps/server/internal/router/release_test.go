package router

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ccobcode/ocellus/internal/node"
	"github.com/ccobcode/ocellus/internal/nodeapi"
)

// 自动更新: 认出节点之后的回答 (含协议不同的 426) 都写着中心带着的节点版本; 节点只凭令牌取它平台的程序, 不看协议版本.
// 开发态的中心不给版本, 也没有程序可取.
func TestNodesFetchTheReleaseTheGatewayCarries(t *testing.T) {
	e := newE2E(t)
	_, token := createNode(t, e, "release-node")
	dir := t.TempDir()
	binary := []byte("node-binary")
	if err := os.WriteFile(filepath.Join(dir, "ocellus-node_linux_amd64"), binary, 0o755); err != nil {
		t.Fatal(err)
	}
	mount := func(version string) *http.ServeMux {
		mux := http.NewServeMux()
		mountNodes(mux, Deps{Services: e.svc, NodeReleases: &node.Releases{Dir: dir, Version: version}})
		return mux
	}
	do := func(mux *http.ServeMux, method, path, bearer, protocol string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+bearer)
		req.Header.Set(nodeapi.ProtocolHeader, protocol)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		return w
	}
	released := mount("9.9.9")
	if w := do(released, "POST", "/api/v1/nodes/heartbeat", token, "1"); w.Code != http.StatusUpgradeRequired || w.Header().Get(nodeapi.ReleaseHeader) != "9.9.9" {
		t.Fatalf("协议不同的节点被拒绝, 拒绝里写着可以换成的版本: %d %q", w.Code, w.Header().Get(nodeapi.ReleaseHeader))
	}
	sum := sha256.Sum256(binary)
	w := do(released, "GET", nodeapi.ReleasePath+"?os=linux&arch=amd64", token, "1")
	if w.Code != http.StatusOK || w.Body.String() != string(binary) || w.Header().Get(nodeapi.ReleaseSHA256Header) != hex.EncodeToString(sum[:]) ||
		w.Header().Get(nodeapi.ReleaseHeader) != "9.9.9" {
		t.Fatalf("取程序只凭令牌: %d %q %v", w.Code, w.Body.String(), w.Header())
	}
	if w := do(released, "GET", nodeapi.ReleasePath+"?os=plan9&arch=amd64", token, "1"); w.Code != http.StatusNotFound {
		t.Fatalf("没有这个平台的程序: %d", w.Code)
	}
	if w := do(released, "GET", nodeapi.ReleasePath+"?os=linux&arch=amd64", "ocn_1_nope", "1"); w.Code != http.StatusUnauthorized {
		t.Fatalf("没有令牌不给程序: %d", w.Code)
	}
	dev := mount(nodeapi.DevVersion)
	if w := do(dev, "POST", "/api/v1/nodes/heartbeat", token, "1"); w.Code != http.StatusUpgradeRequired || w.Header().Get(nodeapi.ReleaseHeader) != "" {
		t.Fatalf("开发态的中心不给版本: %d %q", w.Code, w.Header().Get(nodeapi.ReleaseHeader))
	}
	if w := do(dev, "GET", nodeapi.ReleasePath+"?os=linux&arch=amd64", token, "1"); w.Code != http.StatusNotFound {
		t.Fatalf("开发态的中心没有程序可取: %d", w.Code)
	}
}

// 安装脚本不鉴权; 它凭令牌取这台机器那个平台的程序写进当前目录, 核对 SHA-256 后以 -d 启动, 令牌与中心地址经环境变量交给节点.
// 中心不给程序时脚本以中心的说明退出, 当前目录不留下东西.
func TestNodesInstallScriptFetchesAndStartsTheRelease(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil || runtime.GOOS == "windows" {
		t.Skip("the install script needs sh and curl")
	}
	e := newE2E(t)
	_, token := createNode(t, e, "install-node")
	dir := t.TempDir()
	fake := "#!/bin/sh\necho \"$OCELLUS_NODE_TOKEN $OCELLUS_GATEWAY $*\" > started\n"
	if err := os.WriteFile(filepath.Join(dir, "ocellus-node_"+runtime.GOOS+"_"+runtime.GOARCH), []byte(fake), 0o644); err != nil {
		t.Fatal(err)
	}
	serve := func(version string) *httptest.Server {
		mux := http.NewServeMux()
		mountNodes(mux, Deps{Services: e.svc, NodeReleases: &node.Releases{Dir: dir, Version: version}})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	install := func(srv *httptest.Server) (string, string, error) {
		res, err := http.Get(srv.URL + "/api/v1/nodes/install.sh")
		if err != nil {
			t.Fatal(err)
		}
		script, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("安装脚本不鉴权: %d", res.StatusCode)
		}
		work := t.TempDir()
		cmd := exec.Command("sh", "-s", "--", "--capacity", "4")
		cmd.Dir = work
		cmd.Stdin = strings.NewReader(string(script))
		cmd.Env = append(os.Environ(), "OCELLUS_NODE_TOKEN="+token, "OCELLUS_GATEWAY="+srv.URL+"/")
		out, err := cmd.CombinedOutput()
		return work, string(out), err
	}

	srv := serve("9.9.9")
	work, out, err := install(srv)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if started, _ := os.ReadFile(filepath.Join(work, "started")); string(started) != token+" "+srv.URL+"/ -d --capacity 4\n" {
		t.Fatalf("节点以 -d 与脚本的参数启动, 令牌与中心地址经环境变量: %q", started)
	}
	if entries, _ := os.ReadDir(work); len(entries) != 2 {
		t.Fatalf("当前目录只有 ocellus-node 与它写下的文件: %v", entries)
	}

	work, out, err = install(serve(nodeapi.DevVersion))
	if err == nil || !strings.Contains(out, "this Ocellus carries no node releases") {
		t.Fatalf("中心不给程序时以它的说明退出: %v %s", err, out)
	}
	if entries, _ := os.ReadDir(work); len(entries) != 0 {
		t.Fatalf("失败时不留下文件: %v", entries)
	}
}
