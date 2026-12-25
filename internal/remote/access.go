package remote

import (
	"errors"

	"github.com/monkeyWie/reignhub/internal/control"
)

var errConnectionAuthorization = errors.New("连接授权已失效，请重新连接")

func authorizationFailure(id string, err error) control.Response {
	r := control.Response{ID: id, Sequence: 1, Error: err.Error()}
	if errors.Is(err, errConnectionAuthorization) {
		r.Code = control.ConnectionAuthorizationExpired
	}
	return r
}

func (w *wire) authorize(host, device string, req control.Request) error {
	// Production hosts authenticate the handshake with this local device key.
	// Recheck it for every message and outgoing fragment, including detached P2P.
	if w.opts.ResolveKey != nil {
		if key, ok := w.opts.ResolveKey(device); !ok || key != w.key {
			return errConnectionAuthorization
		}
	}
	return nil
}
