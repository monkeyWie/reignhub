//go:build !js

package hubui

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/agents"
	"github.com/nsgo-dev/nsgo/icons/lucide"
)

func TestBuiltInAgentsHaveIcons(t *testing.T) {
	check := func(id string) {
		t.Helper()
		if icon := agentIcon(id); icon == nil || icon == lucide.Bot() {
			t.Errorf("built-in Agent %q has no brand icon", id)
		}
	}
	check("codex-app")
	for id := range agents.Catalog(nil) {
		check(id)
	}
}
