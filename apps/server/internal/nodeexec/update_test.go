package nodeexec

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/ccobcode/ocellus/internal/nodeapi"
)

// 协议不同 (426) 而中心给了新版本: 节点下载它, 校验 SHA-256, 换掉可执行文件, 以 Restart 停下. 校验对不上, 中心带着的就是正在运行的
// 这个程序, 或节点是开发态的构建时, 可执行文件不变, 节点以中心的拒绝停下.
func TestRunReplacesItselfWithTheOfferedRelease(t *testing.T) {
	binary := []byte("#!/bin/sh\necho 2.0.0\n")
	sum := sha256.Sum256(binary)
	for _, tc := range []struct {
		name, version, sum, running string
		replaced                    bool
	}{
		{name: "the release checks out", version: "1.0.0", sum: hex.EncodeToString(sum[:]), replaced: true},
		{name: "the SHA-256 does not match", version: "1.0.0", sum: strings.Repeat("0", 64)},
		{name: "the release is the running program", version: "1.0.0", sum: hex.EncodeToString(sum[:]), running: string(binary)},
		{name: "a development build", version: nodeapi.DevVersion, sum: hex.EncodeToString(sum[:])},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/v1/nodes/heartbeat", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set(nodeapi.ReleaseHeader, "2.0.0")
				w.WriteHeader(http.StatusUpgradeRequired)
				_, _ = io.WriteString(w, `{"code":426,"message":"run the ocellus-node of the same release","key":"node.upgradeRequired"}`)
			})
			mux.HandleFunc("GET "+nodeapi.ReleasePath, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("os") != runtime.GOOS || r.URL.Query().Get("arch") != runtime.GOARCH || r.Header.Get("Authorization") != "Bearer tok" {
					http.Error(w, "wrong request", http.StatusBadRequest)
					return
				}
				w.Header().Set(nodeapi.ReleaseHeader, "2.0.0")
				w.Header().Set(nodeapi.ReleaseSHA256Header, tc.sum)
				_, _ = w.Write(binary)
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			dir := t.TempDir()
			exe := filepath.Join(dir, "ocellus-node")
			running := cmp.Or(tc.running, "old")
			if err := os.WriteFile(exe, []byte(running), 0o700); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			err := Run(ctx, Config{
				Gateway: srv.URL, Token: "tok", Name: "n", Capacity: 1, PortConcurrency: 1, Version: tc.version,
				StateDir: t.TempDir(), Executable: exe, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			got, rerr := os.ReadFile(exe)
			if rerr != nil {
				t.Fatal(rerr)
			}
			if tc.replaced {
				r, ok := errors.AsType[*Restart](err)
				info, _ := os.Stat(exe)
				if !ok || r.Exe != exe || r.Version != "2.0.0" || string(got) != string(binary) || info.Mode().Perm() != 0o711 {
					t.Fatalf("换上新版本: %v, 内容 %q, 权限 %v", err, got, info.Mode().Perm())
				}
			} else if statusOf(err) != http.StatusUpgradeRequired || string(got) != running {
				t.Fatalf("不换, 以拒绝停下: %v, 内容 %q", err, got)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, ".ocellus-node.update-*")); len(left) != 0 {
				t.Fatalf("下载的临时文件要清掉: %v", left)
			}
		})
	}
}

// 隧道先于领取与心跳被以 426 拒绝时同样换上中心给的版本: 版本取自隧道的回答.
func TestTunnelRefusalUpdatesTheNode(t *testing.T) {
	binary := []byte("#!/bin/sh\necho 2.0.0\n")
	sum := sha256.Sum256(binary)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/nodes/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(nodeapi.ReleaseHeader, "1.0.0")
		_, _ = io.WriteString(w, `{"code":200,"data":{"lost":[]}}`)
	})
	mux.HandleFunc("POST /api/v1/nodes/claim", func(w http.ResponseWriter, r *http.Request) {
		// 读完请求体, 服务端才看得到节点断开 (请求的 ctx 随之结束)
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	mux.HandleFunc("GET "+nodeapi.TunnelPath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(nodeapi.ReleaseHeader, "2.0.0")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = io.WriteString(w, `{"code":426,"message":"run the ocellus-node of the same release","key":"node.upgradeRequired"}`)
	})
	mux.HandleFunc("GET "+nodeapi.ReleasePath, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(nodeapi.ReleaseHeader, "2.0.0")
		w.Header().Set(nodeapi.ReleaseSHA256Header, hex.EncodeToString(sum[:]))
		_, _ = w.Write(binary)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	exe := filepath.Join(t.TempDir(), "ocellus-node")
	if err := os.WriteFile(exe, []byte("old"), 0o700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := Run(ctx, Config{
		Gateway: srv.URL, Token: "tok", Name: "n", Capacity: 1, PortConcurrency: 1, Version: "1.0.0",
		StateDir: t.TempDir(), Executable: exe, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if r, ok := errors.AsType[*Restart](err); !ok || r.Version != "2.0.0" {
		t.Fatalf("Run = %v, want a Restart to 2.0.0", err)
	}
	if got, _ := os.ReadFile(exe); string(got) != string(binary) {
		t.Fatalf("executable = %q, want the release", got)
	}
}
