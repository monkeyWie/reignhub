package relay

import (
	"context"
	"crypto/ed25519"

	"github.com/coder/websocket"
)

// Browser controllers cannot act as operator relay nodes.
func (*controlPool) dialControl(context.Context, string, string, ed25519.PrivateKey) (*websocket.Conn, error) {
	return nil, errAdmission
}
