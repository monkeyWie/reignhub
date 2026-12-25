package control

import (
	"context"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

type removalProvider struct {
	provider.Provider
	caps    provider.Capabilities
	session string
	opts    provider.RemovalOptions
	calls   int
}

func (p *removalProvider) Status(context.Context) provider.Status {
	return provider.Status{State: "ready", Capabilities: p.caps}
}
func (p *removalProvider) RemoveSession(_ context.Context, id string, opts provider.RemovalOptions) error {
	p.session, p.opts = id, opts
	p.calls++
	return nil
}

func TestSessionRemovalUsesSharedMutationBoundary(t *testing.T) {
	p := &removalProvider{caps: provider.Capabilities{SessionDetach: true, SessionDelete: true}}
	receipts := 0
	d := Dispatcher{Providers: map[string]provider.Provider{"test": p}, Execute: func(r Request, call func() Response) Response { receipts++; return call() }}
	for _, method := range []string{"session.detach", "session.delete"} {
		if ReadOnly(method) || CancellableRead(method) {
			t.Fatal("removal must remain a mutation")
		}
		for _, remote := range []bool{false, true} {
			r := Request{ID: "remove", Method: method, Provider: "test", Session: "chosen"}
			var response Response
			if remote {
				response = d.HandleRemote(context.Background(), r)
			} else {
				response = d.HandleRequest(context.Background(), r)
			}
			if response.Error != "" || response.Revision != "" || response.NotModified || p.session != "chosen" || p.opts.DeleteOriginal != (method == "session.delete") {
				t.Fatal(response, p.session, p.opts)
			}
		}
	}
	if receipts != 4 || p.calls != 4 {
		t.Fatal("removal bypassed mutation semantics")
	}
	p.caps.SessionDelete = false
	for _, r := range []Request{
		{Method: "session.delete", Provider: "test", Session: "chosen"},
		{Method: "session.detach", Provider: "test", Session: " "},
	} {
		if response := d.HandleRemote(context.Background(), r); response.Error == "" || p.calls != 4 {
			t.Fatal("unsafe removal accepted", r)
		}
	}
}
