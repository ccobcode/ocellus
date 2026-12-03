// Command ocellus-node 为扫描与探针节点程序, 仅主动外连 Ocellus 中心并支持自动更新.
// 用法见 @docs/operations/deployment.md#添加节点.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/ccobcode/ocellus/internal/nodeexec"
	"github.com/ccobcode/ocellus/internal/scanner"
)

// version 由构建注入 (-ldflags "-X main.version=<版本>").
var version = "dev"

// 令牌经环境变量传入, 避免暴露在进程参数中.
const (
	envGateway = "OCELLUS_GATEWAY"
	envToken   = "OCELLUS_NODE_TOKEN"
)

type options struct {
	nodeexec.Config
	daemon  bool
	pidFile string
	logFile string
}

func parse(args []string, getenv func(string) string, stderr io.Writer) (options, error) {
	var o options
	fs := flag.NewFlagSet("ocellus-node", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.Gateway, "gateway", getenv(envGateway), "Ocellus `url`, e.g. https://ocellus.example.com (env "+envGateway+")")
	fs.StringVar(&o.Token, "token", getenv(envToken), "node `token` from the console nodes page or `ocellus node create` (env "+envToken+")")
	fs.StringVar(&o.Name, "name", "", "instance `name` shown on the nodes page (default: the hostname)")
	fs.IntVar(&o.Capacity, "capacity", 2, "tasks run at the same time")
	fs.IntVar(&o.PortConcurrency, "port-concurrency", scanner.PortConcurrency, "ports probed at the same time on one host")
	fs.BoolVar(&o.daemon, "d", false, "run in the background: print the PID and exit; stop it with kill <pid>")
	fs.StringVar(&o.pidFile, "pid-file", "ocellus-node.pid", "with -d: `file` that receives the PID")
	fs.StringVar(&o.logFile, "log-file", "ocellus-node.log", "with -d: `file` that receives the log")
	fs.Usage = func() {
		_, _ = fmt.Fprintf(stderr, "Usage: ocellus-node --gateway <url> --token <token> [flags]\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	if fs.NArg() > 0 {
		return o, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	if o.Gateway == "" {
		return o, errors.New("--gateway (or " + envGateway + ") is required")
	}
	if o.Token == "" {
		return o, errors.New("--token (or " + envToken + ") is required")
	}
	o.Version = version
	return o, nil
}

// childArgs 生成子进程参数, 令牌改由环境变量传入.
func childArgs(o options) []string {
	args := []string{"--gateway", o.Gateway, "--capacity", strconv.Itoa(o.Capacity), "--port-concurrency", strconv.Itoa(o.PortConcurrency)}
	if o.Name != "" {
		args = append(args, "--name", o.Name)
	}
	return args
}

func main() {
	o, err := parse(os.Args[1:], os.Getenv, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "ocellus-node:", err)
		os.Exit(2)
	}
	if o.daemon {
		exe, err := os.Executable()
		if err == nil {
			err = os.Setenv(envToken, o.Token)
		}
		var pid int
		if err == nil {
			pid, err = daemonize(exe, childArgs(o), o.pidFile, o.logFile)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "ocellus-node:", err)
			os.Exit(1)
		}
		fmt.Printf("ocellus-node running in the background, pid %d (log %s, pid file %s); stop it with: kill %d\n", pid, o.logFile, o.pidFile, pid)
		return
	}
	// 令牌读进配置后从进程环境擦除.
	_ = os.Unsetenv(envToken)

	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	err = nodeexec.Run(ctx, o.Config)
	if r, ok := errors.AsType[*nodeexec.Restart](err); ok {
		slog.Info("restarting the updated ocellus-node", "version", r.Version)
		stop()
		err = restart(r.Exe, childArgs(o), o.Token)
	}
	if err != nil {
		slog.Error("ocellus-node exited with error", "err", err)
		os.Exit(1)
	}
}
