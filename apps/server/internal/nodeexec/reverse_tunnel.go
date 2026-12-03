package nodeexec

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ccobcode/ocellus/internal/dialer"
	"github.com/ccobcode/ocellus/internal/nodeapi"
)

// reverseTunnel 维持到中心的出站 WebSocket+yamux 反向隧道供网桥拨入; 致命拒绝交由 refused, 其余退避重连.
func (a *agent) reverseTunnel(ctx context.Context, stop context.CancelCauseFunc) {
	wsURL, err := tunnelWSURL(a.cfg.Gateway)
	if err != nil {
		a.log.Warn("invalid gateway URL for reverse tunnel", "err", err)
		return
	}
	hdr := http.Header{}
	a.c.setHeaders(hdr)
	hdr.Set(nodeapi.InstanceHeader, a.hello.InstanceID)
	backoff := time.Second
	for ctx.Err() == nil {
		dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		wsConn, resp, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{HTTPHeader: hdr})
		cancel()
		if resp != nil {
			a.c.note(resp)
		}
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			status := 0
			if resp != nil {
				refusal := apiError(resp)
				_ = resp.Body.Close()
				if fatal(refusal) {
					a.refused(ctx, stop, refusal)
					return
				}
				status = refusal.Status
			}
			a.log.Warn("reverse tunnel dial failed", "status", status, "err", err, "retry_in", backoff)
			select {
			case <-time.After(backoff):
			case <-ctx.Done():
				return
			}
			backoff = min(backoff*2, maxBackoff)
			continue
		}

		backoff = time.Second
		a.log.Info("node reverse tunnel connected")
		netConn := websocket.NetConn(ctx, wsConn, websocket.MessageBinary)
		err = dialer.ServeNodeTunnel(ctx, netConn, nil)
		_ = wsConn.Close(websocket.StatusNormalClosure, "")
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.log.Warn("node reverse tunnel closed", "err", err, "retry_in", backoff)
		} else {
			a.log.Info("node reverse tunnel closed; reconnecting", "retry_in", backoff)
		}
		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func tunnelWSURL(gateway string) (string, error) {
	u, err := url.Parse(strings.TrimRight(gateway, "/"))
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	}
	u.Path = strings.TrimRight(u.Path, "/") + nodeapi.TunnelPath
	return u.String(), nil
}
