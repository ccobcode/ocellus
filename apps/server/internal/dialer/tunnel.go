package dialer

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"github.com/hashicorp/yamux"
)

const (
	// RelayMagic 为容器 bridge-relay 就绪握手魔数.
	RelayMagic = "OBR1"

	maxTunnelFrame = 16 << 10
)

type tunnelDialReq struct {
	Network string `json:"network"`
	Addr    string `json:"addr"`
}

type tunnelDialResp struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.LogOutput = io.Discard
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = 20 * time.Second
	cfg.ConnectionWriteTimeout = 15 * time.Second
	return cfg
}

func writeFrame(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(raw) > maxTunnelFrame {
		return errors.New("tunnel frame exceeds limit")
	}
	var hdr [2]byte
	binary.BigEndian.PutUint16(hdr[:], uint16(len(raw)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

func readFrame(r io.Reader, out any) error {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return err
	}
	n := int(binary.BigEndian.Uint16(hdr[:]))
	if n == 0 || n > maxTunnelFrame {
		return fmt.Errorf("invalid tunnel frame length %d", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return err
	}
	return json.Unmarshal(buf, out)
}

// ServeNodeTunnel 运行在节点侧, 接收中心经 yamux 打开的拨号流并在本机网络平面发起连接.
func ServeNodeTunnel(ctx context.Context, conn net.Conn, localDial DialFunc) error {
	if localDial == nil {
		d := &net.Dialer{Timeout: DefaultConnectTimeout, KeepAlive: 30 * time.Second}
		localDial = d.DialContext
	}
	sess, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		return err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, yamux.ErrSessionShutdown) {
				return nil
			}
			return err
		}
		go handleNodeTunnelStream(ctx, stream, localDial)
	}
}

func handleNodeTunnelStream(ctx context.Context, stream net.Conn, localDial DialFunc) {
	defer stream.Close()
	_ = stream.SetReadDeadline(time.Now().Add(15 * time.Second))
	var req tunnelDialReq
	if err := readFrame(stream, &req); err != nil {
		return
	}
	_ = stream.SetReadDeadline(time.Time{})

	network := req.Network
	if network == "" {
		network = "tcp"
	}
	if network != "tcp" && network != "tcp4" && network != "tcp6" && network != "unix" {
		_ = writeFrame(stream, tunnelDialResp{OK: false, Error: fmt.Sprintf("unsupported network %q", network)})
		return
	}
	dctx, cancel := context.WithTimeout(ctx, DefaultConnectTimeout)
	target, err := localDial(dctx, network, req.Addr)
	cancel()
	if err != nil {
		_ = writeFrame(stream, tunnelDialResp{OK: false, Error: err.Error()})
		return
	}
	defer target.Close()
	if err := writeFrame(stream, tunnelDialResp{OK: true}); err != nil {
		return
	}
	pipeBidirectional(stream, target)
}

// TunnelClient 运行在中心侧, 经节点反向隧道打开出站拨号流.
type TunnelClient struct {
	sess *yamux.Session
}

func NewTunnelClient(conn net.Conn) (*TunnelClient, error) {
	sess, err := yamux.Client(conn, yamuxConfig())
	if err != nil {
		return nil, err
	}
	return &TunnelClient{sess: sess}, nil
}

func (c *TunnelClient) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	if c == nil || c.sess == nil || c.sess.IsClosed() {
		return nil, errors.New("node tunnel is disconnected")
	}
	stream, err := c.sess.OpenStream()
	if err != nil {
		return nil, fmt.Errorf("open node tunnel stream: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	if dl, ok := ctx.Deadline(); ok {
		_ = stream.SetDeadline(dl)
	} else {
		_ = stream.SetDeadline(time.Now().Add(DefaultConnectTimeout + 5*time.Second))
	}
	if err := writeFrame(stream, tunnelDialReq{Network: network, Addr: addr}); err != nil {
		stop()
		_ = stream.Close()
		return nil, err
	}
	var resp tunnelDialResp
	if err := readFrame(stream, &resp); err != nil {
		stop()
		_ = stream.Close()
		return nil, err
	}
	stop()
	_ = stream.SetDeadline(time.Time{})
	if !resp.OK {
		_ = stream.Close()
		return nil, errors.New(resp.Error)
	}
	return stream, nil
}

func (c *TunnelClient) IsClosed() bool {
	return c == nil || c.sess == nil || c.sess.IsClosed()
}

func (c *TunnelClient) Wait() {
	if c == nil || c.sess == nil {
		return
	}
	<-c.sess.CloseChan()
}

func (c *TunnelClient) Close() error {
	if c == nil || c.sess == nil {
		return nil
	}
	return c.sess.Close()
}

// WaitRelayReady 等待容器 bridge-relay 输出就绪魔数 RelayMagic.
func WaitRelayReady(ctx context.Context, conn net.Conn, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	var magic [len(RelayMagic)]byte
	if _, err := io.ReadFull(conn, magic[:]); err != nil {
		return fmt.Errorf("wait for container bridge relay ready: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	if string(magic[:]) != RelayMagic {
		return fmt.Errorf("unexpected container bridge relay handshake %q", string(magic[:]))
	}
	return nil
}

// ServeRelayHost 在宿主机侧接收容器 bridge-relay 的 yamux 流并交由 handleConn 处理.
func ServeRelayHost(ctx context.Context, conn net.Conn, handleConn func(context.Context, net.Conn)) error {
	sess, err := yamux.Server(conn, yamuxConfig())
	if err != nil {
		return err
	}
	defer sess.Close()
	stop := context.AfterFunc(ctx, func() { _ = sess.Close() })
	defer stop()

	for {
		stream, err := sess.AcceptStream()
		if err != nil {
			if ctx.Err() != nil || errors.Is(err, io.EOF) || errors.Is(err, yamux.ErrSessionShutdown) {
				return nil
			}
			return err
		}
		go handleConn(ctx, stream)
	}
}
