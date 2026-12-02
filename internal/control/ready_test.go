package control

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

type reconnectingProvider struct {
	provider.Provider
	entered, connected chan struct{}
	sends              atomic.Int32
}

func (p *reconnectingProvider) Status(context.Context) provider.Status {
	select {
	case <-p.connected:
		return provider.Status{State: "connected"}
	default:
		return provider.Status{State: "detected", Detail: "正在连接"}
	}
}
func (p *reconnectingProvider) WaitReady(ctx context.Context) {
	close(p.entered)
	select {
	case <-ctx.Done():
	case <-p.connected:
	}
}
func (p *reconnectingProvider) Send(context.Context, string, string) error {
	p.sends.Add(1)
	return nil
}

func TestRemoteSendDuringReconnect(t *testing.T) {
	for _, mode := range []string{"recover", "cancel", "disable"} {
		t.Run(mode, func(t *testing.T) {
			p := &reconnectingProvider{entered: make(chan struct{}), connected: make(chan struct{})}
			var disabled atomic.Bool
			d := Dispatcher{Providers: map[string]provider.Provider{"codex-app": p}, ProviderEnabled: func(string) bool { return !disabled.Load() }}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan Response, 1)
			go func() {
				done <- d.HandleRemote(ctx, Request{Provider: "codex-app", Session: "fresh", Method: "send", Text: "fixture"})
			}()
			<-p.entered
			switch mode {
			case "cancel":
				cancel()
			case "disable":
				disabled.Store(true)
				close(p.connected)
			default:
				close(p.connected)
			}
			resp := <-done
			if mode == "recover" {
				if resp.Error != "" || p.sends.Load() != 1 {
					t.Fatal(resp, p.sends.Load())
				}
			} else if resp.Error == "" || p.sends.Load() != 0 {
				t.Fatal(resp, p.sends.Load())
			}
		})
	}
}
