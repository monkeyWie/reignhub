package device

import (
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/monkeyWie/reignhub/internal/connectivity"
)

type accountObserverKey struct{}

// WithAccountChange receives a wake after subscription and on each directory edit.
// Readers must fetch an authenticated snapshot, including after reconnecting.
func WithAccountChange(ctx context.Context, changed func(string)) context.Context {
	return context.WithValue(ctx, accountObserverKey{}, changed)
}

func watchAccount(ctx context.Context, service, token string) error {
	changed, _ := ctx.Value(accountObserverKey{}).(func(string))
	if changed == nil {
		return errors.New("account watch requires an observer")
	}
	base, err := ServiceURL(service)
	if err != nil {
		return err
	}
	setup, stop := context.WithTimeout(ctx, connectivity.StageTimeout)
	ws, _, err := websocket.Dial(setup, "ws"+strings.TrimPrefix(base, "http")+"/api/account/device-watch", accountWatchOptions("auth."+base64.RawURLEncoding.EncodeToString([]byte(token))))
	stop()
	if err != nil {
		return err
	}
	defer ws.CloseNow()
	ws.SetReadLimit(256)
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		tick := time.NewTicker(30 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-life.Done():
				return
			case <-tick.C:
				write, stop := context.WithTimeout(life, 10*time.Second)
				err := ws.Write(write, websocket.MessageText, []byte("reign:ping"))
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	for {
		read, stop := context.WithTimeout(life, 90*time.Second)
		_, msg, err := ws.Read(read)
		stop()
		if err != nil {
			return err
		}
		event := string(msg)
		switch {
		case event == "ready", event == "changed", strings.HasPrefix(event, "online:") && len(event) == 39:
			changed(event)
		case event == "reign:pong":
		default:
			return errors.New("invalid account notification")
		}
	}
}
