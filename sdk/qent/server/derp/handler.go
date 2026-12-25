// Package derp is an optional DERP handler. Mount behind an operator-controlled
// TLS endpoint with admission and resource limits.
package derp

import (
	"net/http"

	"tailscale.com/derp/derpserver"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

type Handler struct {
	http.Handler
	s *derpserver.Server
}

func New() *Handler {
	s := derpserver.New(key.NewNode(), logger.Discard)
	return &Handler{derpserver.AddWebSocketSupport(s, derpserver.Handler(s)), s}
}
func (h *Handler) Close() error { return h.s.Close() }
