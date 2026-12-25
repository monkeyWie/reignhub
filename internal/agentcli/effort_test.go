package agentcli

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestSelectEffort(t *testing.T) {
	for _, tc := range []struct {
		requested, want string
		choices         []string
	}{
		{"max", "xhigh", []string{"high", "xhigh", "low"}},
		{"ultra", "max", []string{"persistent", "max", "xhigh"}},
		{"max", "", []string{"ultra", "persistent"}},
		{"persistent", "", []string{"ultra", "max"}},
		{"high", "high", []string{"high", "xhigh", "low"}},
		{"medium", "minimal", []string{"high", "minimal", "off"}},
		{"off", "none", []string{"none", "medium"}},
		{"low", "", []string{"medium", "high"}},
		{"custom", "custom", []string{"custom", "medium"}},
		{"max", "", nil},
	} {
		var c provider.ComposerControl
		for _, id := range tc.choices {
			c.Choices = append(c.Choices, provider.ComposerChoice{ID: id})
		}
		if got := selectEffort(c, tc.requested, false); got != tc.want {
			t.Errorf("%q from %v = %q, want %q", tc.requested, tc.choices, got, tc.want)
		}
	}
}

func TestProfileHonorsUltraAndPersistent(t *testing.T) {
	c := provider.ComposerControl{ID: "effort", Choices: []provider.ComposerChoice{{ID: "max"}, {ID: "ultra"}, {ID: "persistent"}}}
	for _, id := range []string{"max", "ultra", "persistent"} {
		c.Selected = id
		provider.NormalizeEffortControl(&c)
		if selectEffort(c, id, true) != id || observedEffort(c) != id {
			t.Errorf("profile lost %s in %+v", id, c)
		}
	}
	c.Choices = c.Choices[:1]
	if selectEffort(c, "ultra", true) != "" || selectEffort(c, "persistent", true) != "" {
		t.Fatal("saved profile silently accepted max")
	}
}

func TestProfileEffortUsesExactNativeChoice(t *testing.T) {
	c := provider.ComposerControl{Choices: []provider.ComposerChoice{{ID: "native-1", Label: "High"}}}
	if selectEffort(c, "high", true) != "native-1" || selectEffort(c, "native-1", true) != "native-1" ||
		selectEffort(c, "max", true) != "" || selectEffort(c, "low", true) != "" {
		t.Fatal("profile requires a matching native ID or canonical level")
	}
}
