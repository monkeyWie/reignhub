package agentcli

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestExplicitDelegationModel(t *testing.T) {
	const id = `{"providerId":"example","modelId":"sample"}`
	models := []provider.Model{{ID: "normal", Default: true}, {ID: id, Name: "Example Model"}, {ID: "one", Name: "Shared"}, {ID: "two", Name: "Shared"}}
	for _, tc := range []struct{ query, want string }{
		{id, id}, {"example model", id}, {"one", "one"}, {"Shared", ""}, {"Example", ""}, {"missing", ""}, {"", ""},
	} {
		got, err := resolveModel(models, tc.query)
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("model %q = %q, %v", tc.query, got, err)
		}
	}
	base := []string{"run", "local", "zcode", "@current"}
	for _, args := range [][]string{{"--model"}, {"--model", " "}, {"--other", "demo"}, {"--model", "a", "b"}} {
		if (request{Args: append(base, args...), Prompt: "test"}).valid() {
			t.Errorf("accepted %q", args)
		}
	}
	args := append(base, "--model", id)
	if !(request{Args: args, Prompt: "test"}).valid() || delegation.CommandRoute(args) == delegation.CommandRoute(base) {
		t.Fatal("model not bound to route")
	}
}
