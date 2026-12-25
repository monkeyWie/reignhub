//go:build unix

package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

const agyOutput = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
	{"name":"Gemini Models","buckets":[
		{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.45,"reset_time":"2030-01-01T01:02:03Z"},
		{"id":"gemini-5h","window":"5h","remaining_fraction":0,"reset_time":"1970-01-01T00:00:00Z"},
		{"window":"5h","remaining_fraction":1.8},{"window":"weekly"}]},
	{"name":"Claude and GPT models","buckets":[{"window":"5h","remaining_fraction":1}]}
]}}}`

func agyFixture(t *testing.T, version, action string) (*Provider, func() string) {
	t.Helper()
	dir := t.TempDir()
	def := Catalog(nil)["antigravity"]
	def.Command = filepath.Join(dir, "agy")
	def.Env = map[string]string{"HOME": dir, "PATH": "/bin:/usr/bin"}
	script := `#!/bin/sh
echo "$*" >> "$HOME/args"
case "$*" in
  "--version") echo "agy version ` + version + `" ;;
  "login --status")
    if [ -f "$HOME/changed" ]; then echo 'Signed in as another@example.org (consumer).'
    else echo 'Signed in as Somebody@example.org (consumer).'; fi ;;
  "usage --json") ` + action + ` ;;
  *) exit 97 ;;
esac
`
	if err := os.WriteFile(def.Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := &Provider{def: def, id: "antigravity"}
	return p, func() string { data, _ := os.ReadFile(filepath.Join(dir, "args")); return string(data) }
}

func TestAntigravityUsageCLI(t *testing.T) {
	p, calls := agyFixture(t, "1.5.28", "echo '"+agyOutput+"'")
	if u, err := p.Usage(t.Context(), provider.UsageRequest{CachedOnly: true}); err != nil || u.AccountKey != "" || calls() != "" {
		t.Fatal("passive lookup started the CLI")
	}
	u, err := p.Usage(t.Context(), provider.UsageRequest{Identify: true})
	if err != nil || !u.NeedsRead || u.AccountKey == "" || calls() != "--version\nlogin --status\n" {
		t.Fatal("identity lookup", err, calls())
	}
	snapshot, err := p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || snapshot.AccountKey != u.AccountKey || snapshot.Account != "s•••@example.org" || len(snapshot.Windows) != 3 {
		t.Fatal("quota read", err, calls())
	}
	w := snapshot.Windows
	if w[0].Name != "Gemini" || w[0].Minutes != 300 || w[0].UsedPercent != 100 || w[0].ResetsAt != 0 || w[1].Minutes != 10080 || w[1].UsedPercent < 54.99 || w[1].UsedPercent > 55.01 || w[1].ResetsAt != time.Date(2030, 1, 1, 1, 2, 3, 0, time.UTC).Unix() || w[2].Name != "Claude / GPT" || w[2].UsedPercent != 0 {
		t.Fatal("incorrect windows")
	}
	raw, _ := json.Marshal(snapshot)
	if strings.Contains(strings.ToLower(string(raw)), "somebody") {
		t.Fatal("identity leaked")
	}
	_, _ = p.Usage(t.Context(), provider.UsageRequest{})
	cached, _ := p.Usage(t.Context(), provider.UsageRequest{Manual: true})
	if !cached.Cooldown || calls() != "--version\nlogin --status\nusage --json\nlogin --status\n" {
		t.Fatal("redundant refresh", calls())
	}
	p, calls = agyFixture(t, "1.5.22", "echo '"+agyOutput+"'")
	u, err = p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || u.AccountKey != "" || len(u.Windows) != 3 || calls() != "--version\nusage --json\n" {
		t.Fatal("unsupported login probe", calls())
	}
}

func TestAntigravityUsageGuards(t *testing.T) {
	p, calls := agyFixture(t, "1.5.21", "exit 99")
	u, err := p.Usage(t.Context(), provider.UsageRequest{})
	if err != nil || u.Issue != provider.UsageUnsupported || calls() != "--version\n" {
		t.Fatal("old CLI got a prompt", calls())
	}
	p.def.Args = []string{"acp", "--custom"}
	if p.standardAgyCLI() {
		t.Fatal("custom launcher reused")
	}
	p, _ = agyFixture(t, "2.0.1", `touch "$HOME/changed"; echo '`+agyOutput+"'")
	u, err = p.Usage(t.Context(), provider.UsageRequest{})
	if err == nil || len(u.Windows) > 0 || u.AccountKey != "" {
		t.Fatal("accepted result across account switch")
	}
	for _, tc := range []struct{ action, issue string }{
		{`echo "private 403 permission denied" >&2; exit 7`, provider.UsageDenied},
		{`echo '{"status":"ERROR","message":"private 429 Retry-After: 120"}'`, provider.UsageLimited},
		{`echo "private bad json"`, provider.UsageFailed},
		{`printf "%0300000d" 1`, provider.UsageFailed},
	} {
		p, calls = agyFixture(t, "1.5.29", tc.action)
		u, err = p.Usage(t.Context(), provider.UsageRequest{})
		raw, _ := json.Marshal(u)
		if err != nil || u.Issue != tc.issue || u.AccountKey == "" || strings.Contains(string(raw), "private") {
			t.Fatal("unsafe failure", u.Issue, err)
		}
		if tc.issue == provider.UsageLimited && time.Until(time.UnixMilli(u.RetryAt)) < time.Minute {
			t.Fatal("ignored retry time")
		}
		_, _ = p.Usage(t.Context(), provider.UsageRequest{Manual: true})
		if strings.Count(calls(), "usage --json") != 1 {
			t.Fatal(calls())
		}
	}
}
