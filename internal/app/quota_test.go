package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/store"
	"github.com/monkeyWie/reignhub/pkg/appdb"
)

type scheduledAgent struct {
	provider.Provider
	sent  chan string
	usage provider.Usage
}

func (p *scheduledAgent) Status(context.Context) provider.Status {
	return provider.Status{ID: "fixture", State: "ready", Capabilities: provider.Capabilities{Send: true, Usage: true}}
}
func (p *scheduledAgent) Usage(context.Context, provider.UsageRequest) (provider.Usage, error) {
	return p.usage, nil
}
func (p *scheduledAgent) Transcript(_ context.Context, id, _ string) (provider.Transcript, error) {
	return provider.Transcript{Session: provider.Session{ID: id, Status: "idle"}}, nil
}
func (p *scheduledAgent) Send(ctx context.Context, session, text string) error {
	select {
	case p.sent <- session + "/" + text:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestEmbeddedQuotaRestartRecoversWaitingButNeverReplaysSending(t *testing.T) {
	ctx := t.Context()
	c := config.Config{DataDir: t.TempDir()}
	p := &scheduledAgent{sent: make(chan string, 5), usage: provider.UsageIdentity("fixture", "a", "", "")}
	p.usage.Windows = []provider.UsageWindow{{UsedPercent: 10, ResetsAt: time.Now().Unix() + 7200}}
	start := func() *Embedded {
		t.Helper()
		runtime, err := startEmbedded(ctx, c, map[string]provider.Provider{"fixture": p})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { runtime.Close() })
		return runtime
	}
	initial := start()
	for _, id := range []string{"waiting", "indeterminate", "completed"} {
		params, _ := json.Marshal(map[string]any{"id": id, "accountKey": p.usage.AccountKey, "resetsAt": time.Now().Unix() + 3600})
		r := control.Request{ID: id, Provider: "fixture", Session: "thread", Method: "quota.schedule", Text: id, Params: params}
		if err := initial.Call(ctx, r, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := initial.Close(); err != nil {
		t.Fatal(err)
	}
	// Simulate a restart after one reservation became due, one was interrupted
	// in flight, and another returned a durable successful command receipt.
	db, err := store.Open(appdb.Path(c.DataDir))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var command string
	if err = db.QueryRow("SELECT command FROM quota_sends WHERE id='completed'").Scan(&command); err != nil {
		t.Fatal(err)
	}
	job, err := db.LoadQuota(ctx, command)
	if err != nil {
		t.Fatal(err)
	}
	db.Execute(job.Send, func() control.Response { return control.Response{ID: command} })
	if _, err = db.Exec("UPDATE quota_sends SET next_at=0,status=CASE id WHEN 'waiting' THEN 'waiting' ELSE 'sending' END"); err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	restarted := start()
	select {
	case got := <-p.sent:
		if got != "thread/waiting" {
			t.Fatal("replayed a reserved command", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("overdue job not resumed")
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		var rows []control.QuotaItem
		if err := restarted.Call(ctx, control.Request{Method: "quota.list", Provider: "fixture", Session: "thread"}, &rows); err != nil {
			t.Fatal(err)
		}
		if len(rows) == 1 && rows[0].ID == "indeterminate" && rows[0].Status == "uncertain" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("incorrect recovery", rows)
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := restarted.Close(); err != nil {
		t.Fatal(err)
	}
	if len(p.sent) != 0 {
		t.Fatal("duplicate send")
	}
}
