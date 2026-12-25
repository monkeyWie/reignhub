//go:build !js

package device

import (
	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/connectivity"
)

func accountWatchOptions(auth string) *websocket.DialOptions {
	return &websocket.DialOptions{HTTPClient: connectivity.ConnectionWebSocketClient, Subprotocols: []string{"reign.p2p.v1", auth}}
}
