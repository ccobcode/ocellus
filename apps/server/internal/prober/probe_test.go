package prober

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/ssh"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
	"github.com/ccobcode/ocellus/internal/rule"
)

func startTestSSHBridge(t *testing.T, wantUser, wantPass string) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	srvCfg := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if c.User() == wantUser && string(pass) == wantPass {
				return nil, nil
			}
			return nil, fmt.Errorf("rejected")
		},
	}
	srvCfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			rawConn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleTestSSHConn(rawConn, srvCfg)
		}
	}()
	return ln.Addr().String()
}

func handleTestSSHConn(rawConn net.Conn, cfg *ssh.ServerConfig) {
	defer rawConn.Close()
	_, chans, reqs, err := ssh.NewServerConn(rawConn, cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for newChan := range chans {
		switch newChan.ChannelType() {
		case "direct-tcpip":
			var msg struct {
				DestHost string
				DestPort uint32
				OrigHost string
				OrigPort uint32
			}
			if err := ssh.Unmarshal(newChan.ExtraData(), &msg); err != nil {
				_ = newChan.Reject(ssh.Prohibited, err.Error())
				continue
			}
			target := net.JoinHostPort(msg.DestHost, strconv.Itoa(int(msg.DestPort)))
			up, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				_ = up.Close()
				continue
			}
			go ssh.DiscardRequests(chReqs)
			go pipeBothWays(ch, up)
		case "direct-streamlocal@openssh.com":
			var msg struct {
				SocketPath string
				Reserved0  string
				Reserved1  uint32
			}
			if err := ssh.Unmarshal(newChan.ExtraData(), &msg); err != nil {
				_ = newChan.Reject(ssh.Prohibited, err.Error())
				continue
			}
			up, err := net.DialTimeout("unix", msg.SocketPath, 5*time.Second)
			if err != nil {
				_ = newChan.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			ch, chReqs, err := newChan.Accept()
			if err != nil {
				_ = up.Close()
				continue
			}
			go ssh.DiscardRequests(chReqs)
			go pipeBothWays(ch, up)
		default:
			_ = newChan.Reject(ssh.UnknownChannelType, newChan.ChannelType())
		}
	}
}

func pipeBothWays(a io.ReadWriteCloser, b io.ReadWriteCloser) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = io.Copy(a, b)
		_ = a.Close()
	}()
	go func() {
		defer wg.Done()
		_, _ = io.Copy(b, a)
		_ = b.Close()
	}()
	wg.Wait()
}

func TestSSHTunnelDirectTCPIPAndStreamLocal(t *testing.T) {
	bridgeAddr := startTestSSHBridge(t, "ops", "s3cr3t-pass")

	// Start an internal HTTP mock OpenAI server
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "Bearer sk-valid-key" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"invalid_api_key"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("openai-organization", "org-unit-test")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"},{"id":"o3-mini"}]}`))
	}))
	t.Cleanup(apiSrv.Close)

	// Start a local Unix socket echo listener to verify direct-streamlocal@openssh.com
	sockPath := filepath.Join("/tmp", fmt.Sprintf("ocellus-probe-%d.sock", time.Now().UnixNano()))
	_ = os.Remove(sockPath)
	unixLn, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = unixLn.Close()
		_ = os.Remove(sockPath)
	})
	go func() {
		conn, err := unixLn.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte("unix-ok\n"))
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Candidate fallback: first candidate fails auth, second succeeds
	chain, err := OpenChain(ctx, []nodeapi.Hop{{
		HostID:  10,
		Host:    "127.0.0.1",
		Address: bridgeAddr,
		Candidates: []nodeapi.ProbeResource{
			{ID: 1, Kind: "ssh", Username: "ops", Password: "wrong-password"},
			{ID: 2, Kind: "ssh", Username: "ops", Password: "s3cr3t-pass"},
		},
	}}, dialer.OpenOptions{})
	if err != nil {
		t.Fatalf("OpenChain failed: %v", err)
	}
	defer chain.Close()

	// 1) Verify Unix streamlocal tunnel over SSH hop
	uconn, err := chain.DialContext(ctx, "unix", sockPath)
	if err != nil {
		t.Fatalf("DialContext unix over SSH failed: %v", err)
	}
	buf := make([]byte, 32)
	n, _ := uconn.Read(buf)
	_ = uconn.Close()
	if strings.TrimSpace(string(buf[:n])) != "unix-ok" {
		t.Fatalf("unix tunnel read %q, want unix-ok", string(buf[:n]))
	}

	// 2) Verify OpenAI probe routed over 1-hop SSH tunnel
	ps := rule.CompileProbeSet(rule.DefaultProbeRules())
	res, err := probeOpenAI(ctx, chain, nodeapi.ProbeTask{
		ID: 100,
		Resource: nodeapi.ProbeResource{
			ID:       5,
			Kind:     "openai",
			Address:  apiSrv.URL,
			Password: "sk-valid-key",
		},
	}, ps)
	if err != nil {
		t.Fatalf("probeOpenAI over SSH tunnel failed: %v", err)
	}
	if !res.Valid || res.Identity["organization"] != "org-unit-test" || res.Identity["model_count"] != 2 {
		t.Fatalf("unexpected OpenAI result: %+v", res)
	}

	// 3) Verify invalid OpenAI key returns Valid=false without transport error
	badRes, err := probeOpenAI(ctx, chain, nodeapi.ProbeTask{
		ID: 101,
		Resource: nodeapi.ProbeResource{
			ID:       6,
			Kind:     "openai",
			Address:  apiSrv.URL,
			Password: "sk-wrong",
		},
	}, ps)
	if err != nil {
		t.Fatalf("probeOpenAI invalid key returned transport error: %v", err)
	}
	if badRes.Valid || badRes.InvalidError == "" {
		t.Fatalf("expected Valid=false with InvalidError, got %+v", badRes)
	}
}

func TestProbeS3MetadataOnlySampling(t *testing.T) {
	s3Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/" || r.URL.Path == "":
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListAllMyBucketsResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Buckets><Bucket><Name>corp-backups</Name></Bucket></Buckets>
</ListAllMyBucketsResult>`))
		case strings.HasPrefix(r.URL.Path, "/corp-backups") && q.Has("publicAccessBlock"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/corp-backups") && q.Has("policyStatus"):
			_, _ = w.Write([]byte(`<PolicyStatus><IsPublic>true</IsPublic></PolicyStatus>`))
		case strings.HasPrefix(r.URL.Path, "/corp-backups") && q.Has("acl"):
			_, _ = w.Write([]byte(`<AccessControlPolicy><AccessControlList></AccessControlList></AccessControlPolicy>`))
		case strings.HasPrefix(r.URL.Path, "/corp-backups") && q.Get("max-keys") == "1":
			// Anonymous check has no Authorization header
			if r.Header.Get("Authorization") == "" {
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte(`<ListBucketResult><Name>corp-backups</Name></ListBucketResult>`))
				return
			}
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/corp-backups"):
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">
  <Name>corp-backups</Name>
  <Contents><Key>readme.txt</Key><Size>128</Size><LastModified>2026-01-02T03:04:05Z</LastModified></Contents>
  <Contents><Key>prod/dump-2026.sql.gz</Key><Size>409600</Size><LastModified>2026-01-02T03:04:05Z</LastModified></Contents>
</ListBucketResult>`))
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL.String())
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(s3Srv.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	chain, err := OpenChain(ctx, nil, dialer.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Close()

	ps := rule.CompileProbeSet(rule.DefaultProbeRules())
	res, err := probeS3(ctx, chain, nodeapi.ProbeTask{
		ID: 200,
		Resource: nodeapi.ProbeResource{
			ID:       9,
			Kind:     "s3",
			Address:  s3Srv.URL,
			Username: "AKIAIOSFODNN7EXAMPLE",
			Password: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
			Extra:    map[string]any{"path_style": true, "region": "us-east-1"},
		},
	}, ps)
	if err != nil {
		t.Fatalf("probeS3 failed: %v", err)
	}
	if !res.Valid || len(res.Buckets) != 1 {
		t.Fatalf("unexpected S3 result: %+v", res)
	}
	b := res.Buckets[0]
	if b.Exposure != "public-read-list" || !b.AnonVerified || b.SampledKeys != 2 || len(b.SensitiveHits) == 0 {
		t.Fatalf("bucket exposure = %+v, want public-read-list with AnonVerified and sensitive hit on sql.gz", b)
	}
}

func TestProbePostgreSQLAgainstLiveDB(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	setupConn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	_, err = setupConn.Exec(ctx, `CREATE TABLE IF NOT EXISTS probe_test_users (id serial PRIMARY KEY, email text);`)
	_ = setupConn.Close(ctx)
	if err != nil {
		t.Fatal(err)
	}

	chain, err := OpenChain(ctx, nil, dialer.OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Close()

	ps := rule.CompileProbeSet(rule.DefaultProbeRules())
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(int(cfg.Port)))
	res, err := probePostgreSQL(ctx, chain, nodeapi.ProbeTask{
		ID: 300,
		Resource: nodeapi.ProbeResource{
			ID:       12,
			Kind:     "postgresql",
			Address:  addr,
			Username: cfg.User,
			Password: cfg.Password,
			Extra:    map[string]any{"database": cfg.Database},
		},
	}, ps)
	if err != nil {
		t.Fatalf("probePostgreSQL failed: %v", err)
	}
	if !res.Valid {
		t.Fatalf("expected valid PostgreSQL probe, got %+v", res)
	}
	var foundUsers bool
	for _, hit := range res.DBTables {
		if hit.Table == "probe_test_users" {
			foundUsers = true
			break
		}
	}
	if !foundUsers {
		t.Fatalf("expected probe_test_users in DBTables, got %+v", res.DBTables)
	}
}
