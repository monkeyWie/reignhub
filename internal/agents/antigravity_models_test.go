package agents

import (
	"testing"
)

func TestAgyModelFamilies(t *testing.T) {
	models := parseAgyModels("gemini-4-hydrogen-high\tGemini Hydrogen (High)\r\n" +
		"other-low\tOther Low\n" +
		"gemini-4-hydrogen-low\tGemini Hydrogen (Low)\n" +
		"gemini-4-hydrogen-xhigh\tGemini Hydrogen (XHigh)\n" +
		"gemini-4-hydrogen-low\tGemini Hydrogen (Low)\n" +
		"plain\tOther (High)\n" +
		"warning\nno-label\t\ninvalid\tlabel\tprivate\n")
	if len(models) != 3 || models[0].ID != "gemini-4-hydrogen" || models[0].Name != "Gemini Hydrogen" || models[0].Default ||
		models[1].ID != "other-low" || models[1].Effort != nil || models[2].ID != "plain" || models[2].Name != "Other (High)" {
		t.Fatalf("unexpected models %+v", models)
	}
	e := models[0].Effort
	if e == nil || e.ID != "effort" || e.Selected != "" || len(e.Choices) != 3 || e.Choices[0].ID != "low" || e.Choices[1].ID != "high" || e.Choices[2].ID != "xhigh" {
		t.Fatalf("unexpected thought levels %+v", e)
	}
}
