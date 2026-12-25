package codex

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestComposerResourcesNativeInventory(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		params := decodeObject(m.Params)
		switch m.Method {
		case "skills/list":
			if cwds := array(params["cwds"]); len(cwds) != 1 || cwds[0] != "/work" || params["forceReload"] != true {
				t.Errorf("unexpected workspace %s", m.Params)
			}
			return json.RawMessage(`{"data":[
				{"cwd":"/other","skills":[{"name":"wrong","path":"/other/SKILL.md","enabled":true}]},
				{"cwd":"/work","skills":[
					{"name":"review","path":"/review/SKILL.md","enabled":true,"description":"private"},
					{"name":"disabled","path":"/disabled/SKILL.md","enabled":false},
					{"name":"absent","enabled":true},
					{"name":"review","path":"/review/SKILL.md","enabled":true}
				]}]}`), nil
		case "mcpServerStatus/list":
			if params["threadId"] != "session" || params["detail"] != "toolsAndAuthOnly" {
				t.Errorf("unexpected MCP scope %s", m.Params)
			}
			if params["cursor"] == "page-2" {
				return json.RawMessage(`{"data":[{"name":"calendar","runtimeStatus":"connected","tools":{}}]}`), nil
			}
			return json.RawMessage(`{"data":[
				{"name":"fixture","tools":{"write":{"inputSchema":{"private":true}},"list":{}}},
				{"name":"missing","toolsError":"sensitive"},
				{"name":"locked","authStatus":"notLoggedIn","tools":{"login":{}}},
				{"name":"disabled","runtimeStatus":"disabled"},
				{"name":"invalid\nname","tools":{"tool":{}}}
			],"nextCursor":"page-2"}`), nil
		}
		t.Errorf("unexpected method %s", m.Method)
		return nil, nil
	})
	p.created = map[string]*rpc.Client{"session": p.client}
	items, err := p.ComposerResources(provider.WithResourceSession(t.Context(), "session"), "/work")
	want := []provider.ComposerResource{
		{Kind: "skill", Name: "review", Path: "/review/SKILL.md"},
		{Kind: "mcp", Name: "fixture"},
		{Kind: "tool", Name: "list", Server: "fixture"},
		{Kind: "tool", Name: "write", Server: "fixture"},
		{Kind: "mcp", Name: "calendar"},
	}
	if err != nil || !slices.Equal(items, want) {
		t.Fatalf("got %+v, err = %v", items, err)
	}
}

func TestComposerResourcesIndependentFailure(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		if m.Method == "skills/list" {
			if len(array(decodeObject(m.Params)["cwds"])) == 0 {
				return nil, &rpc.Error{Code: -1, Message: "private"}
			}
			return json.RawMessage(`{"data":[{"cwd":"/work","skills":[{"name":"review","path":"/skill","enabled":true}]}]}`), nil
		}
		if m.Method != "mcpServerStatus/list" || decodeObject(m.Params)["threadId"] != nil {
			t.Errorf("unexpected request for unloaded conversation %s %s", m.Method, m.Params)
		}
		return json.RawMessage(`{"data":[{"name":"broken"}],"nextCursor":"repeated"}`), nil
	})
	ctx := provider.WithResourceSession(t.Context(), "external")
	items, err := p.ComposerResources(ctx, "/work")
	if err != nil || len(items) != 1 || items[0].Name != "review" {
		t.Fatalf("MCP failure lost workspace skills or leaked partial results: %+v %v", items, err)
	}
	if _, err = p.ComposerResources(ctx, ""); err != provider.ErrUnavailable {
		t.Fatalf("expected redacted error, got %v", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = p.ComposerResources(cancelled, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestComposerResourcesNativeSubmission(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	requests := make(chan rpc.Message, 2)
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		if m.Method == "thread/resume" {
			return map[string]any{}, nil
		}
		requests <- m
		return map[string]any{}, nil
	})
	selection := []provider.ComposerResource{
		{Kind: "skill", Name: "review", Path: "/review"},
		{Kind: "skill", Name: "review", Path: "/review"},
		{Kind: "mcp", Name: "fixture"},
		{Kind: "skill", Name: "reignhub", Path: "/alias"},
	}
	ctx := provider.WithComposerResources(delegation.WithSkill(t.Context(), func() string { return "/managed" }), selection)
	selection[0].Path = "/changed"
	const prompt = "use $review and $fixture"
	if err := p.Send(ctx, "session", prompt); err != nil {
		t.Fatal(err)
	}
	if err := p.Steer(ctx, "session", "turn", prompt); err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{"turn/start", "turn/steer"} {
		m := <-requests
		items := array(decodeObject(m.Params)["input"])
		if m.Method != method || len(items) != 3 || object(items[0])["text"] != prompt ||
			object(items[1])["path"] != "/managed" || object(items[2])["type"] != "skill" ||
			object(items[2])["name"] != "review" || object(items[2])["path"] != "/review" {
			t.Fatalf("unexpected native input %s %s", m.Method, m.Params)
		}
		if len(submissionInput(ctx, items)) != 3 {
			t.Fatal("rerouting steer added duplicate inputs")
		}
	}
}
