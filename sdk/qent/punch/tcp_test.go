package punch

import (
	"strings"
	"testing"
	"time"
)

func TestInvalidCandidateDoesNotStallShutdown(t *testing.T) {
	a, e := NewTCPAgent(t.Context(), nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	a.AddRemote(TCPCandidate{Kind: "srflx", MappingServer: strings.Repeat("z", 300), Address: "192.0.2.1:1"})
	done := make(chan struct{})
	go func() { a.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown stalled")
	}
}
