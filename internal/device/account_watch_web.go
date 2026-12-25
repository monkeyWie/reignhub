//go:build js

package device

import (
	"github.com/coder/websocket"
)

func accountWatchOptions(auth string) *websocket.DialOptions {
	return &websocket.DialOptions{Subprotocols: []string{"reign.p2p.v1", auth}}
}
