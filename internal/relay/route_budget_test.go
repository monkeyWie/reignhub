package relay

import (
	"testing"
	"time"
)

func TestIdleHostRouteRefreshInterval(t *testing.T) {
	start := time.Unix(100000, 0)
	r := Routes{}
	var fetches int
	for now := start; now.Before(start.Add(24 * time.Hour)); now = now.Add(r.HostRefreshAfter(now)) {
		fetches++
	}
	if fetches != 4 {
		t.Fatalf("empty route plan fetched %d times in 24h", fetches)
	}
	r.Node = &Enrollment{ControlURL: "wss://reignhub.app/api/relay/control"}
	if delay := r.HostRefreshAfter(start); delay != 6*time.Hour {
		t.Fatalf("managed host waits %v, want 6h", delay)
	}
}
