package main

import (
	"errors"
	"io"
	"net"
	"os"
)

// dial 将 stdin/stdout 桥接到容器内 TCP 端口, 供宿主经 docker exec 访问回环服务.
func dial(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: ocellus-workspace dial <host:port>")
	}
	conn, err := net.Dial("tcp", args[0])
	if err != nil {
		return err
	}
	defer conn.Close()
	go func() {
		_, _ = io.Copy(conn, os.Stdin)
		if tc, ok := conn.(*net.TCPConn); ok {
			_ = tc.CloseWrite()
		}
	}()
	_, err = io.Copy(os.Stdout, conn)
	return err
}
