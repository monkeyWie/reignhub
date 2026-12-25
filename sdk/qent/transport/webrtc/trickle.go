package webrtc

import (
	"encoding/json"
	"errors"

	rtc "github.com/pion/webrtc/v4"
)

// Trickle exchanges descriptions immediately. Serialize inbound Candidate and
// Description calls in signal order. Local candidates use OnICECandidate so
// applications can attach their own routing metadata.
type Trickle struct {
	*rtc.PeerConnection
	send    func([]byte) error
	pending []rtc.ICECandidateInit
}

func (p Provider) NewTrickle(send func([]byte) error) (*Trickle, error) {
	pc, err := p.NewPeer()
	if err != nil {
		return nil, err
	}
	return &Trickle{PeerConnection: pc, send: send}, nil
}

func (p *Trickle) Candidate(c rtc.ICECandidateInit) error {
	if p.RemoteDescription() != nil {
		return p.AddICECandidate(c)
	}
	if len(p.pending) >= 256 {
		return errors.New("qent: too many pending candidates")
	}
	p.pending = append(p.pending, c)
	return nil
}

func (p *Trickle) Offer() error { return p.local(p.CreateOffer(nil)) }

func (p *Trickle) Description(s rtc.SessionDescription) error {
	if err := p.SetRemoteDescription(s); err != nil {
		return err
	}
	for _, c := range p.pending {
		_ = p.AddICECandidate(c)
	}
	p.pending = nil
	if s.Type == rtc.SDPTypeOffer {
		return p.local(p.CreateAnswer(nil))
	}
	return nil
}

func (p *Trickle) local(s rtc.SessionDescription, err error) error {
	if err != nil {
		return err
	}
	if err = p.SetLocalDescription(s); err != nil {
		return err
	}
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return p.send(raw)
}
