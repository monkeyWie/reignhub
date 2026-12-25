package agents

import (
	"context"
	"testing"

	acp "github.com/coder/acp-go-sdk"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestACPReplayRetainsVerifiedTurnPrefix(t *testing.T) {
	p := New(t.Context(), "fixture", config.Agent{}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["child"] = &session{}
	p.sessions["child"].Session = provider.Session{ID: "child"}
	turn := func(id, text string) provider.Turn {
		return provider.Turn{ID: id, Status: "completed", Items: []provider.Item{{ID: "input", Role: "user", Text: text}}}
	}
	p.replaceHistory("child", []provider.Turn{turn("first", "inspect"), turn("second", "resume"), turn("third", "verify")})
	if err := p.persist("child"); err != nil {
		t.Fatal(err)
	}
	replay := []provider.Turn{turn("replay-0", "inspect"), turn("replay-1", "changed"), turn("replay-2", "verify")}
	if err := p.retainReplayIDs(t.Context(), "child", replay); err != nil {
		t.Fatal(err)
	}
	if replay[0].ID != "first" || replay[1].ID != "replay-1" || replay[2].ID != "replay-2" {
		t.Fatal("replay IDs crossed a changed input")
	}
}

func TestACPReplayRetainsTimingAndToolsForMatchingTurn(t *testing.T) {
	p := New(t.Context(), "fixture", config.Agent{}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["child"] = &session{}
	p.sessions["child"].Session = provider.Session{ID: "child"}
	stored := []provider.Turn{
		{
			ID:         "turn-1",
			Status:     "completed",
			RecencyAt:  1797940010000,
			DurationMS: ptr(int64(10000)),
			Items: []provider.Item{
				{ID: "u1", Role: "user", Type: "userMessage", Text: "fix sync", TimestampMS: ptr(int64(1797940000000))},
				toolItem("tool-1", "Edit host.go", "completed", "edit", nil),
				{ID: "a1", Role: "assistant", Type: "agentMessage", Text: "done", TimestampMS: ptr(int64(1797940010000))},
			},
		},
		{
			ID:         "turn-2",
			Status:     "completed",
			RecencyAt:  1797940050000,
			DurationMS: ptr(int64(20000)),
			Items: []provider.Item{
				{ID: "u2", Role: "user", Type: "userMessage", Text: "second", TimestampMS: ptr(int64(1797940030000))},
				{ID: "a2", Role: "assistant", Type: "agentMessage", Text: "old reply", TimestampMS: ptr(int64(1797940050000))},
			},
		},
	}
	p.replaceHistory("child", stored)
	if err := p.persist("child"); err != nil {
		t.Fatal(err)
	}
	// ACP replay strips timestamps, durations, and (for turn 1) tool rows.
	// Turn 2's assistant reply changed externally, so its old duration/reply timestamp must not carry over.
	replay := []provider.Turn{
		{
			ID:     "replay-0",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u1", Role: "user", Type: "userMessage", Text: "fix sync"},
				{ID: "r-a1", Role: "assistant", Type: "agentMessage", Text: "done"},
			},
		},
		{
			ID:     "replay-1",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u2", Role: "user", Type: "userMessage", Text: "second"},
				{ID: "r-a2", Role: "assistant", Type: "agentMessage", Text: "updated reply"},
			},
		},
	}
	if err := p.retainReplayIDs(t.Context(), "child", replay); err != nil {
		t.Fatal(err)
	}
	t0 := replay[0]
	if t0.ID != "turn-1" || t0.DurationMS == nil || *t0.DurationMS != 10000 || t0.RecencyAt != 1797940010000 {
		t.Fatalf("lost turn-1 timing: %+v", t0)
	}
	if len(t0.Items) != 3 || t0.Items[0].TimestampMS == nil || *t0.Items[0].TimestampMS != 1797940000000 ||
		t0.Items[1].Role != "tool" || t0.Items[2].TimestampMS == nil || *t0.Items[2].TimestampMS != 1797940010000 {
		t.Fatalf("lost turn-1 items/timestamps: %+v", t0.Items)
	}
	t1 := replay[1]
	if t1.ID != "turn-2" || t1.DurationMS != nil || t1.Items[0].TimestampMS == nil || *t1.Items[0].TimestampMS != 1797940030000 || t1.Items[1].TimestampMS != nil {
		t.Fatalf("changed reply inherited stale timing: %+v", t1)
	}
}

func TestACPReplayRetainsInterleavedAssistantMessagesAndTools(t *testing.T) {
	p := New(t.Context(), "fixture", config.Agent{}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["child"] = &session{}
	p.sessions["child"].Session = provider.Session{ID: "child"}
	stored := []provider.Turn{
		{
			ID:         "turn-1",
			Status:     "completed",
			RecencyAt:  1797940020000,
			DurationMS: ptr(int64(20000)),
			Items: []provider.Item{
				{ID: "u1", Role: "user", Type: "userMessage", Text: "check bug", TimestampMS: ptr(int64(1797940000000))},
				{ID: "a1", Role: "assistant", Type: "agentMessage", Text: "Inspecting files.", TimestampMS: ptr(int64(1797940005000))},
				toolItem("tool-1", "Read composer.go", "completed", "read", nil),
				{ID: "a2", Role: "assistant", Type: "agentMessage", Text: "Fixed the bug.", TimestampMS: ptr(int64(1797940020000))},
			},
		},
	}
	p.replaceHistory("child", stored)
	if err := p.persist("child"); err != nil {
		t.Fatal(err)
	}
	// When ACP session/load omits tool calls between assistant chunks, appendReplay
	// concatenates the assistant messages into one item.
	replay := []provider.Turn{
		{
			ID:     "replay-0",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u1", Role: "user", Type: "userMessage", Text: "check bug"},
				{ID: "r-a1", Role: "assistant", Type: "agentMessage", Text: "Inspecting files.Fixed the bug."},
			},
		},
	}
	if err := p.retainReplayIDs(t.Context(), "child", replay); err != nil {
		t.Fatal(err)
	}
	t0 := replay[0]
	if t0.ID != "turn-1" || t0.DurationMS == nil || *t0.DurationMS != 20000 || len(t0.Items) != 4 {
		t.Fatalf("lost interleaved turn structure or duration: %+v", t0)
	}
	if t0.Items[2].Role != "tool" || t0.Items[3].TimestampMS == nil || *t0.Items[3].TimestampMS != 1797940020000 {
		t.Fatalf("lost tool item or final assistant timestamp: %+v", t0.Items)
	}
}

func TestACPReplayPreservesFailedStatusAttachmentsAndSubsequentTimestamps(t *testing.T) {
	p := New(t.Context(), "antigravity", config.Agent{Protocol: "acp"}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["chat"] = &session{}
	p.sessions["chat"].Session = provider.Session{ID: "chat", Status: "failed"}
	stored := []provider.Turn{
		{
			ID:         "turn-0",
			Status:     "completed",
			RecencyAt:  1797940010000,
			DurationMS: ptr(int64(10000)),
			Items: []provider.Item{
				{
					ID: "u0", Role: "user", Type: "userMessage", Text: "check screenshot",
					Attachments: []provider.Attachment{{ID: "att-1", Kind: "image", MIME: "image/png", Name: "shot.png"}},
					TimestampMS: ptr(int64(1797940000000)),
				},
				{ID: "a0", Role: "assistant", Type: "agentMessage", Text: "Looking into it.", TimestampMS: ptr(int64(1797940010000))},
			},
		},
		{
			ID:         "turn-1",
			Status:     "interrupted",
			RecencyAt:  1797940020000,
			DurationMS: ptr(int64(3000)),
			Items: []provider.Item{
				{ID: "u1", Role: "user", Type: "userMessage", Text: "first follow up", TimestampMS: ptr(int64(1797940017000))},
			},
		},
		{
			ID:         "turn-2",
			Status:     "completed",
			RecencyAt:  1797940050000,
			DurationMS: ptr(int64(25000)),
			Items: []provider.Item{
				{ID: "u2", Role: "user", Type: "userMessage", Text: "second follow up", TimestampMS: ptr(int64(1797940025000))},
				{ID: "a2-1", Role: "assistant", Type: "agentMessage", Text: "Running tests.", TimestampMS: ptr(int64(1797940030000))},
				toolItem("tool-1", "Run tests", "completed", "command", nil),
				toolItem("tool-2", "Build app", "completed", "command", nil),
				{ID: "a2-2", Role: "assistant", Type: "agentMessage", Text: "All passed.", TimestampMS: ptr(int64(1797940050000))},
			},
		},
		{
			ID:          "turn-3",
			Status:      "failed",
			FailureCode: "replyDisconnected",
			RecencyAt:   1797940060000,
			DurationMS:  ptr(int64(2000)),
			Items: []provider.Item{
				{ID: "u3", Role: "user", Type: "userMessage", Text: "restart app", TimestampMS: ptr(int64(1797940060000))},
				toolItem("tool-3", "Launch restart", "inProgress", "command", nil),
				{ID: "e3", Role: "system", Type: "error", Text: "connection closed"},
			},
		},
	}
	p.replaceHistory("chat", stored)
	if err := p.persist("chat"); err != nil {
		t.Fatal(err)
	}

	// Simulate AGY replay:
	// - turn 0 has synthetic [Image output] and multi-root context appended
	// - turn 1 (interrupted, no reply) was merged by appendReplay into turn 2
	// - turn 2 kept 1 of 2 tools and joined assistant text with newline
	// - turn 3 (failed before assistant reply) was replayed as "completed" without error item
	replay := []provider.Turn{
		{
			ID:     "replay-0",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u0", Role: "user", Type: "userMessage", Text: "check screenshotAdditional directories selected for this project: [\"/other\"]\n[Image output]\n"},
				{ID: "r-a0", Role: "assistant", Type: "agentMessage", Text: "Looking into it."},
			},
		},
		{
			ID:     "replay-1",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u12", Role: "user", Type: "userMessage", Text: "first follow upsecond follow up"},
				toolItem("tool-1", "Run tests", "completed", "command", nil),
				{ID: "r-a2", Role: "assistant", Type: "agentMessage", Text: "Running tests.\n\nAll passed."},
			},
		},
		{
			ID:     "replay-2",
			Status: "completed",
			Items: []provider.Item{
				{ID: "r-u3", Role: "user", Type: "userMessage", Text: "restart app"},
				toolItem("tool-3", "Launch restart", "inProgress", "command", nil),
			},
		},
	}
	if err := p.retainReplayIDs(t.Context(), "chat", replay); err != nil {
		t.Fatal(err)
	}
	// Turn 0 restored clean text, attachment, ID, and timestamps.
	if replay[0].ID != "turn-0" || replay[0].Items[0].Text != "check screenshot" || len(replay[0].Items[0].Attachments) != 1 ||
		replay[0].Items[0].TimestampMS == nil || *replay[0].Items[0].TimestampMS != 1797940000000 ||
		replay[0].Items[1].TimestampMS == nil || *replay[0].Items[1].TimestampMS != 1797940010000 {
		t.Fatalf("turn 0 lost clean user text, attachments or timestamps: %+v", replay[0])
	}
	// Merged turn 1+2 aligned to turn-2 and preserved duration, all tools, and timestamps.
	if replay[1].ID != "turn-2" || replay[1].DurationMS == nil || *replay[1].DurationMS != 25000 || countToolItems(replay[1].Items) != 2 {
		t.Fatalf("merged turn lost timing or tools: %+v", replay[1])
	}
	if reply, ok := lastAssistantMessage(replay[1].Items); !ok || reply.TimestampMS == nil || *reply.TimestampMS != 1797940050000 {
		t.Fatalf("merged turn lost assistant timestamp: %+v", replay[1].Items)
	}
	// Final turn preserved failed status, failureCode, user timestamp, and error item.
	if replay[2].ID != "turn-3" || replay[2].Status != "failed" || replay[2].FailureCode != "replyDisconnected" ||
		replay[2].Items[0].TimestampMS == nil || *replay[2].Items[0].TimestampMS != 1797940060000 || !hasErrorItems(replay[2].Items) {
		t.Fatalf("final failed turn lost status, timestamp, or error item: %+v", replay[2])
	}
}

func TestACPReplayRecoversSubsequentTimingAfterPrefixDriftWithoutCrossingIDs(t *testing.T) {
	p := New(t.Context(), "antigravity", config.Agent{Protocol: "acp"}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["chat"] = &session{}
	p.sessions["chat"].Session = provider.Session{ID: "chat", Status: "failed"}
	stored := []provider.Turn{
		{
			ID: "turn-0", Status: "completed",
			Items: []provider.Item{
				{ID: "u0", Role: "user", Type: "userMessage", Text: "old prompt", TimestampMS: ptr(int64(1000))},
				{ID: "a0", Role: "assistant", Type: "agentMessage", Text: "old answer", TimestampMS: ptr(int64(2000))},
			},
		},
		{
			ID: "turn-1", Status: "completed", DurationMS: ptr(int64(5000)),
			Items: []provider.Item{
				{ID: "u1", Role: "user", Type: "userMessage", Text: "follow up", TimestampMS: ptr(int64(3000))},
				{ID: "a1", Role: "assistant", Type: "agentMessage", Text: "verified reply", TimestampMS: ptr(int64(8000))},
			},
		},
		{
			// Even if an earlier buggy replay already overwrote turn-2 to "completed",
			// session.Status == "failed" with no assistant reply heals it back to "failed".
			ID: "turn-2", Status: "completed",
			Items: []provider.Item{
				{ID: "u2", Role: "user", Type: "userMessage", Text: "restart now", TimestampMS: ptr(int64(9000))},
			},
		},
	}
	p.replaceHistory("chat", stored)
	if err := p.persist("chat"); err != nil {
		t.Fatal(err)
	}
	replay := []provider.Turn{
		{
			ID: "replay-0", Status: "completed",
			Items: []provider.Item{
				{ID: "r-u0", Role: "user", Type: "userMessage", Text: "completely altered prompt"},
				{ID: "r-a0", Role: "assistant", Type: "agentMessage", Text: "different answer"},
			},
		},
		{
			ID: "replay-1", Status: "completed",
			Items: []provider.Item{
				{ID: "r-u1", Role: "user", Type: "userMessage", Text: "follow up"},
				{ID: "r-a1", Role: "assistant", Type: "agentMessage", Text: "verified reply"},
			},
		},
		{
			ID: "replay-2", Status: "completed",
			Items: []provider.Item{
				{ID: "r-u2", Role: "user", Type: "userMessage", Text: "restart now"},
			},
		},
	}
	if err := p.retainReplayIDs(t.Context(), "chat", replay); err != nil {
		t.Fatal(err)
	}
	// Turn IDs must NOT cross the diverged prompt at turn 0.
	if replay[1].ID != "replay-1" || replay[2].ID != "replay-2" {
		t.Fatalf("turn IDs crossed diverged prefix: %+v", replay)
	}
	// Verified (user, assistant) pair still recovers original timestamps and duration.
	if replay[1].DurationMS == nil || *replay[1].DurationMS != 5000 ||
		replay[1].Items[0].TimestampMS == nil || *replay[1].Items[0].TimestampMS != 3000 ||
		replay[1].Items[1].TimestampMS == nil || *replay[1].Items[1].TimestampMS != 8000 {
		t.Fatalf("subsequent matching turn lost timestamps/duration: %+v", replay[1])
	}
	// Trailing uncompleted turn healed back to "failed" with its original user timestamp.
	if replay[2].Status != "failed" || replay[2].Items[0].TimestampMS == nil || *replay[2].Items[0].TimestampMS != 9000 {
		t.Fatalf("trailing failed turn was not healed: %+v", replay[2])
	}
}

func TestAppendReplayDoesNotInjectUserAttachmentMarkers(t *testing.T) {
	var turns []provider.Turn
	turns = appendReplay(turns, acp.SessionUpdate{
		UserMessageChunk: &acp.SessionUpdateUserMessageChunk{
			Content: acp.TextBlock("inspect image"),
		},
	})
	turns = appendReplay(turns, acp.SessionUpdate{
		UserMessageChunk: &acp.SessionUpdateUserMessageChunk{
			Content: acp.ContentBlock{Image: &acp.ContentBlockImage{Type: "image", Data: "AAAA", MimeType: "image/png"}},
		},
	})
	turns = appendReplay(turns, acp.SessionUpdate{
		UserMessageChunk: &acp.SessionUpdateUserMessageChunk{
			Content: acp.ContentBlock{Resource: &acp.ContentBlockResource{
				Type: "resource",
				Resource: acp.EmbeddedResourceResource{
					TextResourceContents: &acp.TextResourceContents{Uri: "reignhub://attachment/a1", Text: "secret file body"},
				},
			}},
		},
	})
	turns = appendReplay(turns, acp.SessionUpdate{
		AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{
			Content: acp.TextBlock("done"),
		},
	})
	if len(turns) != 1 || len(turns[0].Items) != 2 || turns[0].Items[0].Text != "inspect image" || turns[0].Items[1].Text != "done" {
		t.Fatalf("unexpected replay turns: %+v", turns)
	}
}

func TestReplayPreservesOnlySelectedTargetOccurrences(t *testing.T) {
	p := New(t.Context(), "fixture", config.Agent{}, t.TempDir(), nil)
	defer p.Close()
	p.sessions["child"] = &session{}
	p.sessions["child"].Session = provider.Session{ID: "child"}
	text := (provider.PromptRoute{Device: "local", Agent: "pi"}).Expand("#Review", false)
	turns := func() []provider.Turn {
		return []provider.Turn{
			{ID: "first", Status: "completed", Items: []provider.Item{{ID: "a", Role: "user", Text: text}}},
			{ID: "second", Status: "completed", Items: []provider.Item{{ID: "b", Role: "user", Text: text}}},
		}
	}
	stored := turns()
	stored[0].Items[0].PromptSpans = provider.PromptSpans{{Start: 0, End: len(text), Label: "#Review"}}
	p.replaceHistory("child", stored)
	if err := p.persist("child"); err != nil {
		t.Fatal(err)
	}
	for _, read := range []func(context.Context, string, []provider.Turn) error{p.retainReplayIDs, p.retainImportedInputs} {
		replay := turns()
		if err := read(t.Context(), "child", replay); err != nil {
			t.Fatal(err)
		}
		if len(replay[0].Items[0].PromptSpans) != 1 || len(replay[1].Items[0].PromptSpans) != 0 {
			t.Fatal("replay mixed up selected and typed messages")
		}
	}
}
