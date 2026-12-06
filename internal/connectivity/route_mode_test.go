package connectivity

import (
	"context"
	"testing"
	"time"
)

func TestModeChangeDuringDialDiscardsLatePeer(t *testing.T) {
	ctx, m := WithRouteMode(t.Context(), false)
	started, done := make(chan struct{}), make(chan struct{})
	go func() { <-started; m.Set(true); close(done) }()
	discarded := 0
	v, forced, err := DialRoutes(ctx, false, func(setup context.Context, relay bool) (int, error) {
		if relay {
			return 2, nil
		}
		close(started)
		select {
		case <-setup.Done():
			return 1, nil
		case <-time.After(time.Second):
			t.Fatal("old dial not canceled")
			return 0, nil
		}
	}, func(peer int) { discarded = peer })
	<-done
	if err != nil || !forced || v != 2 || discarded != 1 || ctx.Err() != nil {
		t.Fatal(v, forced, err, discarded)
	}
}
