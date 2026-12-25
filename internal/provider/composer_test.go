package provider

import "testing"

func TestNormalizeEffortLevel(t *testing.T) {
	for _, tc := range []struct {
		id, label string
		want      EffortLevel
	}{
		{"none", "None", EffortOff},
		{"off", "Off", EffortOff},
		{"disabled", "Disabled", EffortOff},
		{"enabled", "Enabled", EffortOn},
		{"enabled", "Adaptive", EffortAdaptive},
		{"auto", "Auto", EffortAuto},
		{"minimal", "Minimal", EffortMinimal},
		{"low", "Low", EffortLow},
		{"medium", "Medium (Default)", EffortMedium},
		{"high", "High Thinking", EffortHigh},
		{"xhigh", "Extra High", EffortXHigh},
		{"extra_high", "Extra High", EffortXHigh},
		{"very-high", "Very High", EffortXHigh},
		{"max", "Maximum", EffortMax},
		{"ultra", "Ultra", EffortUltra},
		{"custom-u", "极致", EffortUltra},
		{"persistent", "Persistent", EffortPersistent},
		{"custom-p", "持续执行", EffortPersistent},
		{"custom-x", "极高", EffortXHigh},
		{"short", "Short", ""},
		{"deep", "Deep", ""},
	} {
		if got := NormalizeEffortLevel(tc.id, tc.label); got != tc.want {
			t.Errorf("NormalizeEffortLevel(%q, %q) = %q, want %q", tc.id, tc.label, got, tc.want)
		}
	}
}

func TestDistinctEffortChoices(t *testing.T) {
	c := ComposerControl{ID: "effort", Selected: "ultra", Choices: []ComposerChoice{
		{ID: "max"}, {ID: "vendor-id", Label: "Ultra"}, {ID: "ultra"}, {ID: "persistent"},
	}}
	NormalizeEffortControl(&c)
	if c.SelectedEffort != EffortUltra || SameEffort("max", "ultra") || SameEffort("ultra", "persistent") {
		t.Fatalf("distinct effort modes collapsed: %+v", c)
	}
	for _, id := range []string{"max", "ultra", "persistent"} {
		if got := SelectEffortChoice(c, id); got.ID != id {
			t.Errorf("selected %s instead of native %s", got.ID, id)
		}
	}
}

func TestNormalizeAndResolveComposerChange(t *testing.T) {
	effort := ComposerControl{
		ID:       "acp:thought_level",
		Selected: "extra_high",
		Choices: []ComposerChoice{
			{ID: "none", Label: "Off"},
			{ID: "high", Label: "High"},
			{ID: "extra_high", Label: "Extra High"},
		},
	}
	NormalizeEffortControl(&effort)
	if effort.Kind != "effort" || effort.SelectedEffort != EffortXHigh {
		t.Fatalf("normalized effort = %+v", effort)
	}
	if effort.Choices[0].EffortLevel != EffortOff || effort.Choices[2].EffortLevel != EffortXHigh {
		t.Fatalf("normalized effort choices = %+v", effort.Choices)
	}
	perm := ComposerControl{
		ID:       "acp:mode",
		Selected: "default",
		Choices: []ComposerChoice{
			{ID: "default", Label: "Default", PermissionMode: PermissionAsk},
			{ID: "reignhub:full-access", Label: "Full", PermissionMode: PermissionFull},
		},
	}
	NormalizePermissionControl(&perm)
	if perm.SelectedPermission != PermissionAsk || !perm.Choices[1].FullAccess {
		t.Fatalf("normalized permission = %+v", perm)
	}
	controls := []ComposerControl{effort, perm}

	got, err := ResolveComposerChange(controls, ComposerChange{Control: "effort", Value: "xhigh"})
	if err != nil || got.Control != "acp:thought_level" || got.Value != "extra_high" {
		t.Fatalf("resolve effort = %+v, err=%v", got, err)
	}
	got, err = ResolveComposerChange(controls, ComposerChange{Control: "permission", Value: "full"})
	if err != nil || got.Control != "acp:mode" || got.Value != "reignhub:full-access" {
		t.Fatalf("resolve permission = %+v, err=%v", got, err)
	}
	if _, err := ResolveComposerChange(controls, ComposerChange{Control: "permission", Value: "read-only"}); err == nil {
		t.Fatal("accepted unavailable permission mode")
	}
}

func TestPermissionInheritable(t *testing.T) {
	for _, mode := range []PermissionMode{PermissionReadOnly, PermissionAsk, PermissionAcceptEdits, PermissionAutoReview, PermissionFull} {
		if !mode.Inheritable() {
			t.Errorf("%q should be inheritable", mode)
		}
	}
	for _, mode := range []PermissionMode{"", PermissionPlan, PermissionGuarded} {
		if mode.Inheritable() {
			t.Errorf("%q must not be inheritable", mode)
		}
	}
}
