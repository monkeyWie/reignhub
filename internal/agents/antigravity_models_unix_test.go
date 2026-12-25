//go:build unix

package agents

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestAgyDraftDiscoveryAndFirstSettings(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	def := Catalog(nil)["antigravity"]
	def.Command = filepath.Join(dir, "agy")
	def.Env = map[string]string{"HOME": dir, "PATH": "/bin:/usr/bin", "TEST_EXE": exe, "REIGN_AGENT_FIXTURE": "acp", "REIGN_TEST_AGY": "1"}
	script := `#!/bin/sh
echo "$*" >> "$HOME/args"
case "$*" in
  acp) exec "$TEST_EXE" -test.run=TestAgentProcessFixture -- ;;
  --help) echo '  models    List available models' >&2 ;;
  models) pwd > "$HOME/cwd"; printf 'model/a\tModel A\nmodel/b-high\tModel B (High)\nmodel/b-low\tModel B (Low)\n' ;;
  *) exit 97 ;;
esac
`
	if err = os.WriteFile(def.Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	p := New(ctx, "antigravity", def, dir, nil)
	t.Cleanup(func() { _ = p.Close() })
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", workspace} {
		var models []provider.Model
		if path == "" {
			models, err = p.Models(ctx)
		} else {
			models, err = p.ProjectModels(ctx, path)
		}
		if err != nil || len(models) != 2 || models[1].ID != "model/b" || models[1].Effort == nil {
			t.Fatal("draft catalogue", models, err)
		}
	}
	calls, _ := os.ReadFile(filepath.Join(dir, "args"))
	cwd, _ := os.ReadFile(filepath.Join(dir, "cwd"))
	if string(calls) != "acp\n--help\nmodels\n--help\nmodels\n" || len(p.sessions) != 0 || filepath.Base(strings.TrimSpace(string(cwd))) != filepath.Base(workspace) {
		t.Fatalf("unexpected draft side effects or directory %q %q", calls, cwd)
	}
	s, err := p.Create(ctx, provider.CreateOptions{CWD: workspace, Model: "model/b"})
	if err != nil {
		t.Fatal(err)
	}
	if err = p.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "effort", Model: "model/b", Value: "high"}); err != nil {
		t.Fatal(err)
	}
	controls, err := p.ComposerControls(ctx, s.ID, "model/b")
	if err != nil || len(controls) != 3 || controls[0].Selected != "model/b" || controls[2].ID != "effort" || controls[2].Selected != "high" {
		t.Fatal("first settings", controls, err)
	}
	if _, err := p.Create(ctx, provider.CreateOptions{CWD: workspace, Model: "missing"}); err == nil {
		t.Fatal("accepted an unavailable model")
	}
}

func TestAgyModelDiscoveryGuards(t *testing.T) {
	for _, tc := range []struct{ help, action, calls string }{
		{"  acp  Start server", "exit 97", "--help\n"},
		{"  models  List models", "echo 'private data'; exit 1", "--help\nmodels\n"},
		{"  models  List models", "echo 'private data'", "--help\nmodels\n"},
	} {
		p, calls := agyFixture(t, "1.6.2", "exit 97")
		script := "#!/bin/sh\necho \"$*\" >> \"$HOME/args\"\ncase \"$*\" in\n--help) echo '" + tc.help + "' ;;\nmodels) " + tc.action + " ;;\nesac\n"
		if err := os.WriteFile(p.def.Command, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		p.probe = &acpRuntime{host: p}
		if m, err := p.Models(t.Context()); err == nil || len(m) != 0 || strings.Contains(err.Error(), "private") || calls() != tc.calls {
			t.Fatal("unsafe discovery", err, calls())
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := p.Models(ctx); err != context.Canceled || calls() != tc.calls {
			t.Fatal(err, calls())
		}
		p.def.Args = []string{"acp", "--custom"}
		if m, err := p.ProjectModels(t.Context(), t.TempDir()); err != nil || len(m) != 0 || calls() != tc.calls {
			t.Fatal("custom command reinterpreted", err, calls())
		}
	}
}
