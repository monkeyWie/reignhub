package remote

import (
	"strings"
	"testing"
)

func TestRelaySupportsHTTPAndHTTPS(t *testing.T) {
	p := Pairing{Host: strings.Repeat("h", 32), Key: strings.Repeat("ab", 32), RelayToken: "test-token"}
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"ws://127.0.0.1:7443", true},
		{"ws://10.0.4.191:7443", true},
		{"ws://example.com:7443", true},
		{"ws://8.8.8.8:7443", true},
		{"wss://example.com", true},
	} {
		p.Relay = tc.url
		if err := p.Validate(); (err == nil) != tc.ok {
			t.Errorf("URL=%s: err=%v, want accepted=%v", tc.url, err, tc.ok)
		}
	}
}
