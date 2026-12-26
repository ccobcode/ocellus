package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
)

const relayMagic = "OBR1"

type stdioConn struct {
	r io.ReadCloser
	w io.WriteCloser
}

func (c stdioConn) Read(p []byte) (int, error)  { return c.r.Read(p) }
func (c stdioConn) Write(p []byte) (int, error) { return c.w.Write(p) }
func (c stdioConn) Close() error {
	_ = c.r.Close()
	return c.w.Close()
}

// bridgeRelay 监听容器回环端口，并打开宿主建好的 TUN 网卡（若有），就绪后向 stdout 写入魔数 "OBR1"，再经 stdin/stdout 的 yamux 流转发至宿主机网桥。
// 参数依次为监听地址与 TUN 流量点名的网桥（缺省走组织默认网桥）。
func bridgeRelay(args []string) error {
	addr := "127.0.0.1:1080"
	if len(args) > 0 && args[0] != "" {
		addr = args[0]
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("bridge-relay listen %s: %w", addr, err)
	}
	defer ln.Close()
	dev, err := attachTun()
	if err != nil {
		return fmt.Errorf("bridge-relay: %w", err)
	}

	if _, err := io.WriteString(os.Stdout, relayMagic); err != nil {
		return fmt.Errorf("bridge-relay write ready handshake: %w", err)
	}

	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 20 * time.Second
	cfg.ConnectionWriteTimeout = 15 * time.Second

	sess, err := yamux.Client(stdioConn{r: os.Stdin, w: os.Stdout}, cfg)
	if err != nil {
		return fmt.Errorf("bridge-relay yamux client: %w", err)
	}
	defer sess.Close()

	go func() {
		<-sess.CloseChan()
		_ = ln.Close()
	}()
	if dev != nil {
		defer dev.Close()
		bridge := ""
		if len(args) > 1 {
			bridge = args[1]
		}
		dial, err := relayDialer(func() (net.Conn, error) { return sess.OpenStream() }, bridge)
		if err != nil {
			return fmt.Errorf("bridge-relay: %w", err)
		}
		go func() {
			// 网卡停止服务时结束中继，宿主在下一条命令前重建。
			_ = serveTun(dev, dial)
			_ = sess.Close()
		}()
	}

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || sess.IsClosed() {
				return nil
			}
			return err
		}
		go func(local net.Conn) {
			stream, err := sess.OpenStream()
			if err != nil {
				_ = local.Close()
				return
			}
			splice(local, stream)
		}(conn)
	}
}

// splice 双向转发两条连接，直到两个方向都结束，再关闭二者。
func splice(a, b net.Conn) {
	defer a.Close()
	defer b.Close()
	var wg sync.WaitGroup
	copyHalf := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		} else {
			_ = dst.Close()
		}
	}
	wg.Go(func() { copyHalf(b, a) })
	wg.Go(func() { copyHalf(a, b) })
	wg.Wait()
}
