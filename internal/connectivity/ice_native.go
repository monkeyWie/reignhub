//go:build !js

package connectivity

import (
	"github.com/pion/webrtc/v4"
	"strings"
)

func STUNOnly(servers []webrtc.ICEServer) []webrtc.ICEServer {
	result := []webrtc.ICEServer{}
	seen := map[string]bool{}
	for _, server := range servers {
		for _, raw := range server.URLs {
			if strings.HasPrefix(raw, "stun:") && !seen[raw] {
				result = append(result, webrtc.ICEServer{URLs: []string{raw}})
				seen[raw] = true
			}
		}
	}
	return result
}

func (p Policy) Servers() []webrtc.ICEServer {
	return STUNOnly([]webrtc.ICEServer{{URLs: p.PublicSTUN}, {URLs: p.SelfSTUN}})
}
