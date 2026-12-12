package control

import (
	"context"
	"testing"
	"time"
)

func TestMutationIsolationAndCancellation(t *testing.T) {
	d := new(Dispatcher)
	held, finish := make(chan struct{}), make(chan struct{})
	d.Execute = func(r Request, _ func() Response) Response {
		if r.ID == "owner" {
			close(held)
			<-finish
		}
		return Response{ID: r.ID}
	}
	r := Request{ID: "owner", Method: "send", Provider: "codex-app", Session: "a"}
	done := make(chan Response, 1)
	go func() { done <- d.HandleRequest(context.Background(), r) }()
	<-held
	defer func() {
		close(finish)
		<-done
		if len(d.mutations.active) != 0 {
			t.Error("idle queue retained")
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	other := Request{ID: "other", Method: "send", Provider: "pi", Session: "70"}
	if got := d.HandleRequest(ctx, other); got.Error != "" {
		t.Fatal(got.Error)
	}
	wait, stop := context.WithTimeout(ctx, 20*time.Millisecond)
	defer stop()
	next := r
	next.ID = "waiting"
	if got := d.HandleRequest(wait, next); got.Error != context.DeadlineExceeded.Error() {
		t.Fatalf("queued write: %+v", got)
	}
}
