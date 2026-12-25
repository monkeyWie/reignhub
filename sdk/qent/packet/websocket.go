package packet

import (
	"context"
	"errors"
	"github.com/coder/websocket"
)

const NodeProtocol = "qent.packet.v1"

func WebSocketLink(ws *websocket.Conn) *Link {
	ctx, cancel := context.WithCancel(context.Background())
	conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
	ws.SetReadLimit(32771)
	l := &Link{done: make(chan struct{}), Network: "WSS", LocalAddress: conn.LocalAddr().String(), PeerAddress: conn.RemoteAddr().String(), close: func() {
		// Discarding a candidate must not wait for the WebSocket close handshake.
		cancel()
		_ = ws.CloseNow()
		_ = conn.Close()
	}}
	l.addLane(conn)
	return l
}

func DialWebSocket(ctx context.Context, address string) (*Link, error) {
	ws, _, err := websocket.Dial(ctx, address, &websocket.DialOptions{Subprotocols: []string{NodeProtocol}})
	if err != nil {
		return nil, err
	}
	if ws.Subprotocol() != NodeProtocol {
		ws.Close(websocket.StatusNormalClosure, "")
		return nil, errors.New("invalid node protocol")
	}
	return WebSocketLink(ws), nil
}
