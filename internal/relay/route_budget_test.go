package relay

import (
	"testing"
	"time"
)

func TestIdleHostRouteBudgetAndManagedFallback(t *testing.T) {
	start := time.Unix(100000, 0)
	r := Routes{Expires: start.Unix() + 180}
	var fetches int
	for now := start; now.Before(start.Add(24 * time.Hour)); now = now.Add(r.HostRefreshAfter(now)) {
		fetches++
	}
	if fetches != 4 {
		t.Fatalf("empty route plan fetched %d times in 24h", fetches)
	}
	r.Node = &Enrollment{Issuer: "service"}
	if delay := r.HostRefreshAfter(start); delay != 2*time.Minute {
		t.Fatalf("managed host waits %v", delay)
	}
	source := &RouteCredentials{}
	source.Store(&r)
	beforeExpiry := start.Add(110 * time.Second)
	if source.NeedsRenewal(beforeExpiry) {
		t.Fatal("unused managed route triggered renewal")
	}
	source.consumers.Add(1)
	if !source.NeedsRenewal(beforeExpiry) || source.NeedsRenewal(start) {
		t.Fatal("live link missed its renewal window")
	}
	r.Expires = 0
	if source.NeedsRenewal(beforeExpiry) {
		t.Fatal("self-hosted grant triggered renewal")
	}
}
