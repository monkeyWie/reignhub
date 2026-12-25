package codex

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestCodexDelegationLiveCommandMissingFromHistory(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		switch m.Method {
		case "thread/read":
			return json.RawMessage(`{"thread":{"id":"parent","cwd":"/work"}}`), nil
		case "thread/turns/list":
			return json.RawMessage(`{"data":[{"id":"turn","status":"inProgress","items":[{"id":"u","type":"userMessage","content":[{"type":"text","text":"fixture"}]}]}]}`), nil
		}
		t.Errorf("unexpected method %s", m.Method)
		return nil, nil
	})
	p.observeStream(rpc.Message{Method: "item/started", Params: json.RawMessage(`{"threadId":"parent","turnId":"turn","item":{"type":"commandExecution","id":"command","status":"inProgress","command":"printf fixture | '/Applications/ReignHub.app/Contents/MacOS/ReignHub' agent run local zcode '@current'"}}`)})
	check := &delegation.CommandCheck{Session: "parent", Route: delegation.CommandRoute([]string{"run", "local", "zcode", "@current"})}
	for _, ctx := range []context.Context{t.Context(), delegation.WithCommandCheck(t.Context(), check)} {
		snapshot, err := p.Transcript(ctx, "parent", "")
		if err != nil || len(snapshot.Turns) != 1 || len(snapshot.Turns[0].Items) != 1 || snapshot.Turns[0].Items[0].Role != "user" {
			t.Fatal("live proof changed history", err)
		}
		if (check.VerifiedTurn == "turn") != (delegation.CheckFor(ctx) != nil) {
			t.Fatal("incorrect live verification")
		}
	}
}

func TestCodexDelegationCommandLifetime(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	start := rpc.Message{Method: "item/started", Params: json.RawMessage(`{"threadId":"parent","turnId":"turn","item":{"type":"commandExecution","id":"command","status":"inProgress","command":"ReignHub agent match 'https://relay.example|laptop' zcode"}}`)}
	verified := func(session, turn, agent string) bool {
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
		defer cancel()
		check := &delegation.CommandCheck{Session: session, Route: delegation.CommandRoute([]string{"match", "https://relay.example|laptop", agent})}
		p.stream().verifyCommand(ctx, check, provider.Turn{ID: turn, Status: "inProgress"})
		return check.VerifiedTurn == turn
	}
	p.observeStream(start)
	if verified("parent2", "turn", "zcode") || verified("parent", "turn2", "zcode") || verified("parent", "turn", "other") {
		t.Fatal("accepted mismatched route")
	}
	for _, end := range []rpc.Message{
		{Method: "item/completed", Params: json.RawMessage(`{"threadId":"parent","turnId":"turn","item":{"type":"commandExecution","id":"command","status":"completed"}}`)},
		{Method: "turn/completed", Params: json.RawMessage(`{"threadId":"parent","turn":{"id":"turn","status":"completed"}}`)},
		{Method: "error", Params: json.RawMessage(`{"threadId":"parent","turnId":"turn","willRetry":false}`)},
		{Method: "thread/closed", Params: json.RawMessage(`{"threadId":"parent"}`)},
		{Method: "disconnect"},
	} {
		p.observeStream(start)
		if !verified("parent", "turn", "zcode") {
			t.Fatal("missing start")
		}
		if end.Method == "disconnect" {
			p.clearRoute("service")
		} else {
			p.observeStream(end)
		}
		if verified("parent", "turn", "zcode") {
			t.Fatal("stale command after", end.Method)
		}
	}
}

func TestCodexAgentActivityCommands(t *testing.T) {
	const ref = "abcdef0123456789abcdef0123456789.1234567890abcdef1234567890abcdef"
	for _, test := range []struct {
		args    []string
		command string
	}{
		{[]string{"exec", "https://relay.example|mac"}, `printf '%s' '{"argv":["pwd"]}' | '/Applications/ReignHub.app/Contents/MacOS/ReignHub' agent exec 'https://relay.example|mac'`},
		{[]string{"pull", "https://relay.example|mac", "~/results.log", "/tmp/results.log"}, `ReignHub agent pull 'https://relay.example|mac' '~/results.log' /tmp/results.log`},
		{[]string{"push", "https://relay.example|mac", "/tmp/release.dmg", "~/release.dmg"}, `ReignHub agent push 'https://relay.example|mac' /tmp/release.dmg '~/release.dmg'`},
		{[]string{"run", "--profile", ref}, `printf 'inspect' | '/Applications/ReignHub.app/Contents/MacOS/ReignHub' agent run --profile ` + ref},
		{[]string{"plan", "--profile", ref, "auto", "https://relay.example|windows-host", "codex-app", "auto"}, `'/Applications/ReignHub.app/Contents/MacOS/ReignHub' agent plan --profile ` + ref + ` auto 'https://relay.example|windows-host' codex-app auto < plan.json`},
	} {
		t.Run(test.args[0], func(t *testing.T) {
			p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
			msg, err := json.Marshal(map[string]any{"threadId": "parent", "turnId": "turn", "item": map[string]any{"type": "commandExecution", "id": "command", "status": "inProgress", "command": test.command}})
			if err != nil {
				t.Fatal(err)
			}
			p.observeStream(rpc.Message{Method: "item/started", Params: msg})
			check := &delegation.CommandCheck{Session: "parent", Route: delegation.CommandRoute(test.args)}
			p.stream().verifyCommand(t.Context(), check, provider.Turn{ID: "turn", Status: "inProgress"})
			if check.VerifiedTurn != "turn" {
				t.Fatal("missing active command proof")
			}
		})
	}
}
