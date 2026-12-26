package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"
)

const (
	// BridgeRelayAddr 为容器回环上的统一网桥代理监听地址（支持 HTTP CONNECT 与 SOCKS5）。
	BridgeRelayAddr = "127.0.0.1:1080"
	relayMagic      = "OBR1"
)

type BridgePolicy struct {
	HasDefault bool
	Tun        bool
}

// BridgeHooks 将沙箱容器接入宿主统一网桥中继与路由策略；Policy 报错时拒绝执行命令，避免绕过默认网桥直连。
type BridgeHooks struct {
	ServeConn func(ctx context.Context, conn net.Conn)
	Policy    func(ctx context.Context) (BridgePolicy, error)
}

type activeRelay struct {
	run    string
	cancel context.CancelFunc
	conn   net.Conn
	done   chan struct{}
}

func (r *activeRelay) stop() {
	if r == nil {
		return
	}
	r.cancel()
	_ = r.conn.Close()
}

func (r *activeRelay) alive() bool {
	if r == nil {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// dialExec 在容器内执行 cmd 并将 stdin/stdout 封装为 net.Conn（丢弃 stderr）。
func (d *dockerAPI) dialExec(ctx context.Context, name string, cmd ...string) (net.Conn, error) {
	created, err := d.ExecCreate(ctx, name, client.ExecCreateOptions{
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		Cmd:          cmd,
	})
	if err != nil {
		return nil, err
	}
	attached, err := d.ExecAttach(ctx, created.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, io.Discard, attached.Reader)
		_ = pw.CloseWithError(err)
	}()
	return &sandboxExecConn{Conn: attached.Conn, out: pr, resp: attached.HijackedResponse}, nil
}

type sandboxExecConn struct {
	net.Conn
	out  *io.PipeReader
	resp client.HijackedResponse
	once sync.Once
}

func (c *sandboxExecConn) Read(p []byte) (int, error) { return c.out.Read(p) }
func (c *sandboxExecConn) Close() error {
	c.once.Do(func() {
		c.resp.Close()
		_ = c.out.Close()
	})
	return nil
}

func (b *Box) bridgePolicy(ctx context.Context) (BridgePolicy, error) {
	if b == nil || b.cfg.Bridge == nil || b.cfg.Bridge.Policy == nil {
		return BridgePolicy{}, nil
	}
	pol, err := b.cfg.Bridge.Policy(ctx)
	if err != nil {
		return BridgePolicy{}, fmt.Errorf("sandbox: read the egress policy: %w", err)
	}
	return pol, nil
}

func (b *Box) stopRelay() {
	b.relayMu.Lock()
	r := b.relay
	b.relay = nil
	b.relayMu.Unlock()
	r.stop()
}

// ensureBridgeRelay 按需安装辅助程序并在容器回环启动 bridge-relay，经 yamux 将连接复用至宿主 Bridge.ServeConn；全程持 relayMu，并发调用只启动一个中继。
func (b *Box) ensureBridgeRelay(ctx context.Context, run string) error {
	if b.cfg.Bridge == nil || b.cfg.Bridge.ServeConn == nil {
		return nil
	}
	b.relayMu.Lock()
	defer b.relayMu.Unlock()
	if b.relay != nil && b.relay.run == run && b.relay.alive() {
		return nil
	}
	b.relay.stop()
	b.relay = nil

	if err := b.installHelper(ctx); err != nil {
		return err
	}

	conn, err := b.api.dialExec(ctx, b.cfg.Name, helperPath, "bridge-relay", BridgeRelayAddr)
	if err != nil {
		return fmt.Errorf("sandbox: start bridge relay: %w", err)
	}
	stopWait := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	var magic [len(relayMagic)]byte
	_, rerr := io.ReadFull(conn, magic[:])
	stopWait()
	_ = conn.SetReadDeadline(time.Time{})
	if rerr != nil || string(magic[:]) != relayMagic {
		_ = conn.Close()
		b.helperRun.Store("") // 辅助程序可能已被容器内进程删改，下次重装
		if rerr != nil {
			return fmt.Errorf("sandbox: bridge relay handshake failed: %w", rerr)
		}
		return fmt.Errorf("sandbox: unexpected bridge relay handshake %q", string(magic[:]))
	}

	ycfg := yamux.DefaultConfig()
	ycfg.LogOutput = io.Discard
	ycfg.EnableKeepAlive = true
	ycfg.KeepAliveInterval = 20 * time.Second
	ycfg.ConnectionWriteTimeout = 15 * time.Second

	sess, err := yamux.Server(conn, ycfg)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("sandbox: bridge relay mux server: %w", err)
	}

	rctx, cancel := context.WithCancel(context.Background())
	ar := &activeRelay{
		run:    run,
		cancel: cancel,
		conn:   conn,
		done:   make(chan struct{}),
	}
	serveConn := b.cfg.Bridge.ServeConn
	go func() {
		defer close(ar.done)
		defer sess.Close()
		defer conn.Close()
		stop := context.AfterFunc(rctx, func() { _ = sess.Close() })
		defer stop()
		for {
			stream, err := sess.AcceptStream()
			if err != nil {
				if rctx.Err() == nil && !errors.Is(err, io.EOF) && !errors.Is(err, yamux.ErrSessionShutdown) {
					slog.Debug("sandbox: bridge relay accept ended", "container", b.cfg.Name, "err", err)
				}
				return
			}
			go serveConn(rctx, stream)
		}
	}()

	b.relay = ar

	// 按需写入 proxychains4 配置，供非代理感知工具经 127.0.0.1:1080 出网
	conf := "strict_chain\nproxy_dns\nquiet_mode\ntcp_read_time_out 45000\ntcp_connect_time_out 8000\n[ProxyList]\nsocks5 127.0.0.1 1080\n"
	_, _ = b.api.run(ctx, b.cfg.Name, []string{"sh", "-c", "if [ -w /etc ] || [ -w /etc/proxychains4.conf ]; then cat > /etc/proxychains4.conf; fi"}, nil, "/", strings.NewReader(conf), io.Discard, io.Discard)
	return nil
}

func (b *Box) bridgeEnv(ctx context.Context) ([]string, error) {
	if b == nil || b.cfg.Mode != ModeDocker || b.cfg.Bridge == nil || b.cfg.Bridge.ServeConn == nil {
		return nil, nil
	}
	httpProxy := "http://" + BridgeRelayAddr
	socksProxy := "socks5h://" + BridgeRelayAddr
	pol, err := b.bridgePolicy(ctx)
	if err != nil {
		return nil, err
	}
	if !pol.HasDefault {
		return []string{"OCELLUS_BRIDGE_PROXY=" + httpProxy}, nil
	}
	return []string{
		"OCELLUS_BRIDGE_PROXY=" + httpProxy,
		"http_proxy=" + httpProxy,
		"https_proxy=" + httpProxy,
		"all_proxy=" + socksProxy,
		"HTTP_PROXY=" + httpProxy,
		"HTTPS_PROXY=" + httpProxy,
		"ALL_PROXY=" + socksProxy,
		"no_proxy=127.0.0.1,localhost",
		"NO_PROXY=127.0.0.1,localhost",
	}, nil
}
