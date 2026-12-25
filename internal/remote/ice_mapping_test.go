package remote

import (
	"context"
	"testing"
	"time"

	"github.com/monkeyWie/qent/punch"
	qroute "github.com/monkeyWie/qent/route"
	"github.com/pion/ice/v4"
	"github.com/pion/stun/v3"
)

// Use two real STUN responders. Only the responder that supplied a selected
// candidate's mapping may appear on its route.
func TestSelectedSTUNSource(t *testing.T) {
	var urls []*stun.URI
	for range 2 {
		server, err := punch.ListenSTUN("127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = server.Close() })
		uri, err := stun.ParseURI("stun:" + server.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		urls = append(urls, uri)
	}
	start := func(url *stun.URI) (*ice.Agent, *iceMappingNet, ice.Candidate) {
		t.Helper()
		n := newICEMappingNet()
		a, err := ice.NewAgent(&ice.AgentConfig{Net: n, Urls: []*stun.URI{url}, NetworkTypes: []ice.NetworkType{ice.NetworkTypeUDP4}, CandidateTypes: []ice.CandidateType{ice.CandidateTypeServerReflexive}, MulticastDNSMode: ice.MulticastDNSModeDisabled})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = a.Close() })
		found := make(chan ice.Candidate, 1)
		if err = a.OnCandidate(func(c ice.Candidate) {
			if c != nil {
				found <- c
			}
		}); err != nil {
			t.Fatal(err)
		}
		if err = a.GatherCandidates(); err != nil {
			t.Fatal(err)
		}
		select {
		case c := <-found:
			return a, n, c
		case <-time.After(3 * time.Second):
			t.Fatal("STUN binding did not produce a candidate")
		}
		return nil, nil, nil
	}
	a, n, local := start(urls[0])
	b, peerNet, remote := start(urls[1])
	localSource, remoteSource := iceSource(n, local), iceSource(peerNet, remote)
	if localSource != qroute.NodeAddress(urls[0].String()) || remoteSource != qroute.NodeAddress(urls[1].String()) {
		t.Fatalf("mapping services %q and %q", localSource, remoteSource)
	}
	if err := a.AddRemoteCandidate(remote); err != nil {
		t.Fatal(err)
	}
	if err := b.AddRemoteCandidate(local); err != nil {
		t.Fatal(err)
	}
	user, pwd, _ := a.GetLocalUserCredentials()
	peerUser, peerPwd, _ := b.GetLocalUserCredentials()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	accepted := make(chan error, 1)
	go func() { _, err := b.Accept(ctx, user, pwd); accepted <- err }()
	if _, err := a.Dial(ctx, peerUser, peerPwd); err != nil {
		t.Fatal(err)
	}
	if err := <-accepted; err != nil {
		t.Fatal(err)
	}
	pair, err := a.GetSelectedCandidatePair()
	if err != nil || pair == nil || iceSource(n, pair.Local) != localSource {
		t.Fatal("incorrect selected STUN mapping", err)
	}
}
func iceSource(n *iceMappingNet, candidate ice.Candidate) string {
	if candidate.Type() != ice.CandidateTypeServerReflexive || candidate.RelatedAddress() == nil {
		return ""
	}
	return n.source(candidate.Address(), candidate.Port(), candidate.RelatedAddress().Port)
}
