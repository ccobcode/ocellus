package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// helperEnv 让测试二进制以后台进程替身运行 (见 TestMain).
const helperEnv = "OCELLUS_NODE_DAEMON_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		// 后台进程替身: 记下收到的令牌, 等 SIGTERM 后退出.
		fmt.Println("helper started with token", os.Getenv(envToken))
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGTERM)
		<-sig
		fmt.Println("helper stopped")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestParseReadsFlagsAndEnvironment(t *testing.T) {
	o, err := parse(nil, env(map[string]string{envGateway: "https://ocellus.example.com", envToken: "ocn_1_env"}), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if o.Gateway != "https://ocellus.example.com" || o.Token != "ocn_1_env" || o.Capacity != 2 || o.PortConcurrency != 384 ||
		o.daemon || o.pidFile != "ocellus-node.pid" || o.logFile != "ocellus-node.log" || o.Version != version {
		t.Fatalf("defaults = %+v", o)
	}
	o, err = parse([]string{"--gateway", "http://10.0.0.5:10600", "--token", "ocn_2_flag", "--name", "kali-01", "--capacity", "4",
		"--port-concurrency", "128", "-d", "--pid-file", "/run/n.pid", "--log-file", "/var/log/n.log"}, env(map[string]string{envToken: "ocn_1_env"}), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if o.Gateway != "http://10.0.0.5:10600" || o.Token != "ocn_2_flag" || o.Name != "kali-01" || o.Capacity != 4 || o.PortConcurrency != 128 ||
		!o.daemon || o.pidFile != "/run/n.pid" || o.logFile != "/var/log/n.log" {
		t.Fatalf("flags = %+v", o)
	}
	for _, args := range [][]string{{"--token", "t"}, {"--gateway", "http://x"}, {"--gateway", "http://x", "--token", "t", "extra"}} {
		if _, err := parse(args, env(nil), &bytes.Buffer{}); err == nil {
			t.Errorf("parse(%q) accepted, want an error", args)
		}
	}
	if _, err := parse([]string{"-h"}, env(nil), &bytes.Buffer{}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h = %v, want flag.ErrHelp", err)
	}
}

func TestChildArgsKeepSettingsWithoutDaemonFlagsOrToken(t *testing.T) {
	o, err := parse([]string{"--gateway", "http://10.0.0.5:10600", "--token", "ocn_2_secret", "--name", "kali-01", "-d", "--pid-file", "p"}, env(nil), &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	args := childArgs(o)
	want := []string{"--gateway", "http://10.0.0.5:10600", "--capacity", "2", "--port-concurrency", "384", "--name", "kali-01"}
	if !slices.Equal(args, want) {
		t.Fatalf("child args = %q, want %q", args, want)
	}
	back, err := parse(args, env(map[string]string{envToken: o.Token}), &bytes.Buffer{})
	if err != nil || back.daemon || back.Gateway != o.Gateway || back.Token != o.Token || back.Name != o.Name ||
		back.Capacity != o.Capacity || back.PortConcurrency != o.PortConcurrency {
		t.Fatalf("the child parses its args to %+v, %v; want the same settings in the foreground", back, err)
	}
}

func TestDaemonizeStartsADetachedProcess(t *testing.T) {
	dir := t.TempDir()
	pidFile, logFile := filepath.Join(dir, "ocellus-node.pid"), filepath.Join(dir, "ocellus-node.log")
	t.Setenv(helperEnv, "1")
	t.Setenv(envToken, "ocn_7_from_env")

	pid, err := daemonize(os.Args[0], []string{"-test.run=^$"}, pidFile, logFile)
	if err != nil {
		t.Fatal(err)
	}
	stopped := false
	t.Cleanup(func() {
		if !stopped {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			var ws syscall.WaitStatus
			_, _ = syscall.Wait4(pid, &ws, 0, nil)
		}
	})
	if raw, _ := os.ReadFile(pidFile); strings.TrimSpace(string(raw)) != strconv.Itoa(pid) {
		t.Fatalf("pid file holds %q, want %d", raw, pid)
	}
	// Setsid: the process leads its own session and process group, detached from the terminal.
	if pgid, err := syscall.Getpgid(pid); err != nil || pgid != pid {
		t.Fatalf("process group of %d = %d, %v; want its own group", pid, pgid, err)
	}
	waitLog(t, logFile, "helper started with token ocn_7_from_env")

	if _, err := daemonize(os.Args[0], nil, pidFile, logFile); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("a second start = %v, want already running", err)
	}

	// kill <pid> stops it.
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	var ws syscall.WaitStatus
	if _, err := syscall.Wait4(pid, &ws, 0, nil); err != nil || ws.ExitStatus() != 0 {
		t.Fatalf("wait = %v, exit %d", err, ws.ExitStatus())
	}
	stopped = true
	waitLog(t, logFile, "helper stopped")
	if _, alive := running(pidFile); alive {
		t.Fatal("the stopped process still counts as running")
	}
}

func waitLog(t *testing.T, path, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, _ := os.ReadFile(path)
		if strings.Contains(string(raw), want) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("log %s = %q, want a line %q", path, raw, want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
