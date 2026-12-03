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

// bridgeRelay 监听容器回环端口, 绑定后向 stdout 写入魔数 "OBR1", 再经 stdin/stdout 的 yamux 流转发至宿主机网桥.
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

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) || sess.IsClosed() {
				return nil
			}
			return err
		}
		go func(local net.Conn) {
			defer local.Close()
			stream, err := sess.OpenStream()
			if err != nil {
				return
			}
			defer stream.Close()
			var wg sync.WaitGroup
			wg.Add(2)
			copyHalf := func(dst, src net.Conn) {
				defer wg.Done()
				_, _ = io.Copy(dst, src)
				if cw, ok := dst.(interface{ CloseWrite() error }); ok {
					_ = cw.CloseWrite()
				} else {
					_ = dst.Close()
				}
			}
			go copyHalf(stream, local)
			go copyHalf(local, stream)
			wg.Wait()
		}(conn)
	}
}
