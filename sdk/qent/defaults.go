//go:build !js && !qent_minimal

package qent

import (
	"github.com/monkeyWie/qent/provider"
	"github.com/monkeyWie/qent/transport/quic"
	"github.com/monkeyWie/qent/transport/tcp"
	"github.com/monkeyWie/qent/transport/webrtc"
	"github.com/monkeyWie/qent/traversal"
)

func defaults(c Config) []provider.Transport {
	var mapper traversal.Mapper
	if c.PortMapping {
		mapper = traversal.Gateway{}
	}
	return []provider.Transport{
		quic.Provider{STUN: append([]string(nil), c.STUN...), Mapper: mapper},
		tcp.Provider{STUN: append([]string(nil), c.STUN...), Mapper: mapper},
		webrtc.Provider{STUN: c.stunURLs()},
	}
}
