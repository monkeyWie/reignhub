package agents

import (
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

const agyQuotaNotice = "\n⚠ 5-hour third-party usage limit reached. Switch to Gemini models or wait for your limit to reset. Resets in 4h47m59s.\n"

const agyWeeklyQuotaNotice = "\n⚠ Third-party quota reached. Please switch to Gemini models or upgrade your subscription to increase your limits. Resets in 162h51m37s.\n"

func agyQuotaFixture(t *testing.T) *Provider {
	p := New(t.Context(), "antigravity", config.Agent{Protocol: "acp", Command: "agy", Args: []string{"acp"}}, t.TempDir(), nil)
	t.Cleanup(func() { p.Close() })
	p.sessions["s"] = &session{}
	p.sessions["s"].Session = provider.Session{ID: "s", Status: "completed", ProviderID: p.id, Model: "claude-opus-5-5"}
	return p
}

func TestAGYQuotaStreamAndQueue(t *testing.T) {
	t.Run("five-hour", func(t *testing.T) { checkAGYQuotaStreamAndQueue(t, agyQuotaNotice) })
	t.Run("weekly", func(t *testing.T) { checkAGYQuotaStreamAndQueue(t, agyWeeklyQuotaNotice) })
}

func checkAGYQuotaStreamAndQueue(t *testing.T, notice string) {
	t.Helper()
	p := agyQuotaFixture(t)
	p.caps.QueueInput = true
	p.enabled = true
	s := p.sessions["s"]
	s.turn, s.sending = "t", true
	s.pending = []queuedInput{{QueuedMessage: provider.QueuedMessage{ID: "pending"}}}
	s.Turns = []provider.Turn{{ID: "t", Status: "inProgress", Items: []provider.Item{{ID: "u", Type: "userMessage", Role: "user", Text: "request"}}}}
	s.mark(0, 0)
	epoch, cursor := p.log.Position()
	rev := p.usageCache.Revision()
	p.text("s", "partial response")
	p.updateTool("s", toolItem("tool", "read", "completed", "read", nil))
	p.text("s", notice[:25])
	p.text("s", notice[25:])
	p.finish("s", "t", nil)
	if p.usageCache.Revision() == rev || !s.paused || s.preparing {
		t.Fatal("queue continued or usage cache not invalidated")
	}
	batch, err := p.log.Probe(t.Context(), "s", epoch, cursor)
	if err != nil {
		t.Fatal(err)
	}
	var cleared, terminal bool
	for _, e := range batch.Events {
		if e.Kind == "item" && e.Item != nil && e.Item.Role == "assistant" && e.Item.Text == "" && e.Item.Status == "failed" {
			cleared = true
		}
		if e.Kind == "turn" && e.Status == "failed" && e.FailureCode == provider.UsageLimitExceeded && e.QuotaGroup == provider.QuotaGroupThirdParty && cleared {
			terminal = true
		}
	}
	if !terminal {
		t.Fatal("notice was not cleared before the terminal quota event")
	}
	h, err := p.Transcript(t.Context(), "s", "")
	if err != nil || len(h.Turns) != 1 || h.Turns[0].QuotaGroup != provider.QuotaGroupThirdParty || h.Turns[0].Status != "failed" {
		t.Fatalf("missing persisted quota failure: %v", err)
	}
	items := h.Turns[0].Items
	if len(items) < 3 || items[1].Text != "partial response" || items[2].Role != "tool" || joinedAssistantText(items) != "partial response" {
		t.Fatal("lost the reply/tool or retained the raw warning")
	}
}

func TestAGYQuotaStoredAndReplayed(t *testing.T) {
	t.Run("five-hour", func(t *testing.T) { checkAGYQuotaStoredAndReplayed(t, agyQuotaNotice) })
	t.Run("weekly", func(t *testing.T) { checkAGYQuotaStoredAndReplayed(t, agyWeeklyQuotaNotice) })
}

func checkAGYQuotaStoredAndReplayed(t *testing.T, notice string) {
	t.Helper()
	p := agyQuotaFixture(t)
	fixture := func() provider.Turn {
		return provider.Turn{ID: "orig", Status: "completed", Items: []provider.Item{
			{ID: "u", Role: "user", Type: "userMessage", Text: "request"},
			{ID: "a", Role: "assistant", Type: "agentMessage", Text: "partial" + notice},
		}}
	}
	p.replaceHistory("s", []provider.Turn{fixture()})
	if err := p.persist("s"); err != nil {
		t.Fatal(err)
	}
	h, err := p.Transcript(t.Context(), "s", "")
	if err != nil || h.Session.Status != "failed" || len(h.Turns) != 1 || h.Turns[0].FailureCode != provider.UsageLimitExceeded || h.Turns[0].QuotaGroup != provider.QuotaGroupThirdParty || joinedAssistantText(h.Turns[0].Items) != "partial" {
		t.Fatalf("stored warning projection failed: %v", err)
	}
	replay := []provider.Turn{fixture()}
	replay[0].ID = "replay"
	if err := p.retainReplayIDs(t.Context(), "s", replay); err != nil {
		t.Fatal(err)
	}
	if replay[0].ID != "orig" || replay[0].QuotaGroup != provider.QuotaGroupThirdParty || replay[0].Status != "failed" || joinedAssistantText(replay[0].Items) != "partial" {
		t.Fatal("replay lost quota context")
	}
}

func TestAGYQuotaWrappedCountdown(t *testing.T) {
	notice := strings.Replace(agyWeeklyQuotaNotice, ". Resets in ", ".\r\nResets in ", 1)
	notice = strings.Replace(notice, "⚠", "⚠️", 1)
	turn := provider.Turn{Status: "completed", Items: []provider.Item{{Role: "assistant", Type: "agentMessage", Text: "prior reply" + notice}}}
	if agyQuotaTail(&turn) != provider.QuotaGroupThirdParty || turn.Items[0].Text != "prior reply" || turn.FailureCode != provider.UsageLimitExceeded {
		t.Fatal("wrapped weekly notice did not preserve the preceding reply and report quota exhaustion")
	}
}

func TestAGYQuotaConservative(t *testing.T) {
	for _, item := range []provider.Item{
		{Role: "user", Type: "userMessage", Text: agyQuotaNotice},
		{Role: "assistant", Type: "agentMessage", Text: "quoted " + strings.TrimSpace(agyWeeklyQuotaNotice)},
		{Role: "assistant", Type: "agentMessage", Text: agyWeeklyQuotaNotice + "more text"},
		{Role: "assistant", Type: "agentMessage", Text: strings.Replace(agyWeeklyQuotaNotice, "162h51m37s", "invalid", 1)},
		{Role: "assistant", Type: "agentMessage", Text: strings.Replace(agyQuotaNotice, "4h47m59s", "162h51m37s", 1)},
		{Role: "tool", Type: "tool", Text: agyQuotaNotice},
		{Role: "assistant", Type: "agentMessage", Text: agyQuotaNotice + "normal reply"},
		{Role: "assistant", Type: "agentMessage", Text: "quoted " + strings.TrimSpace(agyQuotaNotice)},
		{Role: "assistant", Type: "agentMessage", Text: strings.Replace(agyQuotaNotice, "4h47m59s", "broken", 1)},
	} {
		turns := []provider.Turn{{Status: "completed", Items: []provider.Item{item}}}
		agyQuotaHistory(turns)
		if turns[0].Status != "completed" || turns[0].Items[0].Text != item.Text {
			t.Fatal("misclassified a nonterminal or malformed warning")
		}
	}
}
