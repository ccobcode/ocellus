package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/ccobcode/ocellus/runtime/internal/editor/sandbox"
)

// terminalProtocol 为终端 WebSocket 子协议, 握手沿用外层路由鉴权.
const terminalProtocol = "ocellus.terminal"

// terminal 提供工作空间交互终端 WebSocket (二进制帧下发输出, 文本帧接收 input/resize); shell 退出以 1000 关闭并附退出码.
func (h *Handler) terminal(w http.ResponseWriter, r *http.Request) {
	id, valid := h.workspaceID(w, r)
	if !valid {
		return
	}
	// 跨站 WebSocket 劫持由外层路由按 Sec-Fetch-Site 拒绝 (auth.crossSite), 会话 Cookie 带 SameSite=Lax.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{terminalProtocol}, InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(1 << 20)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-h.Closing:
			cancel()
		case <-ctx.Done():
		}
	}()
	size := func(k string, def, max int) int {
		n, err := strconv.Atoi(r.URL.Query().Get(k))
		if err != nil || n < 2 {
			return def
		}
		return min(n, max)
	}
	term, err := h.openTerminal(ctx, id, size("cols", 80, 1000), size("rows", 24, 500))
	if err != nil {
		// WebSocket 关闭原因上限 123 字节, 截断至 120 字节并清理无效 UTF-8.
		reason := err.Error()
		_ = conn.Close(websocket.StatusInternalError, strings.ToValidUTF8(reason[:min(len(reason), 120)], ""))
		return
	}
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		buf := make([]byte, 32<<10)
		for {
			n, err := term.Read(buf)
			if n > 0 {
				wctx, wcancel := context.WithTimeout(ctx, 10*time.Second)
				werr := conn.Write(wctx, websocket.MessageBinary, buf[:n])
				wcancel()
				if werr != nil {
					cancel()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	go func() {
		defer cancel()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var m struct {
				Type string `json:"type"`
				Data string `json:"data"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &m) != nil {
				continue
			}
			switch m.Type {
			case "input":
				if _, err := term.Write([]byte(m.Data)); err != nil {
					return
				}
			case "resize":
				if m.Cols >= 2 && m.Rows >= 2 {
					_ = term.Resize(min(m.Cols, 1000), min(m.Rows, 500))
				}
			}
		}
	}()
	select {
	case <-exited:
		code := term.Close()
		_ = conn.Close(websocket.StatusNormalClosure, strconv.Itoa(code))
	case <-ctx.Done():
		term.Close()
		_ = conn.CloseNow()
	}
}

func (h *Handler) openTerminal(ctx context.Context, workspaceID int64, cols, rows int) (*sandbox.Terminal, error) {
	ws, err := h.Workspace.Open(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws.Box() == nil {
		return nil, errors.New("this workspace has no usable execution environment")
	}
	return ws.Box().Terminal(ctx, cols, rows)
}
