package delegation

import (
	"strings"
	"testing"
)

func TestLiteralRemoteRoute(t *testing.T) {
	const device = "https://relay.example:26330|windows-host"
	match := CommandRoute([]string{"match", device, "codex-app"})
	run := CommandRoute([]string{"run", device, "codex-app", "@device"})
	for _, tc := range []struct {
		command string
		want    Route
	}{
		{`"/Applications/ReignHub.app/Contents/MacOS/ReignHub" agent match 'https://relay.example:26330|windows-host' codex-app`, match},
		{`& "C:\Program Files\ReignHub.exe" agent match "https://relay.example:26330|windows-host" codex-app | Out-String`, match},
		{`printf '%s' 'one | two' | ReignHub agent run 'https://relay.example:26330|windows-host' codex-app '@device'`, run},
		{`ReignHub agent match https://relay.example:26330|windows-host codex-app`, Route{}},
		{`ReignHub agent match 'https://relay.example:26330|windows-host' | codex-app`, Route{}},
		{`ReignHub agent match "https://relay.example:26330|windows-host codex-app`, Route{}},
		{`echo "ReignHub agent match 'https://relay.example:26330|windows-host' codex-app"`, Route{}},
	} {
		if got := literalRoute(tc.command); got != tc.want {
			t.Errorf("unexpected route for %q", tc.command)
		}
	}
	if literalRoute(`ReignHub agent match 'https://relay.example:26330|other-host' codex-app`) == match ||
		literalRoute(`ReignHub agent match 'https://other.example:26330|windows-host' codex-app`) == match {
		t.Error("both halves of the remote device ID must match")
	}
}

func TestRunEffortBoundToCommand(t *testing.T) {
	base := []string{"run", "local", "codex-app", "@current"}
	for _, args := range [][]string{{"--effort", "high"}, {"--effort", "max", "--model", "example"}, {"--model", "example", "--effort", "low"}} {
		full := append(base, args...)
		opts, ok := ParseRun(full)
		if !ok || opts.Effort == "" || CommandRoute(full) == CommandRoute(base) {
			t.Fatal("effort missing from active route", args)
		}
	}
	for _, args := range [][]string{{"--effort"}, {"--effort", "  "}, {"--effort", "high", "--effort", "low"}, {"--model", "--effort"}} {
		if _, ok := ParseRun(append(base, args...)); ok {
			t.Fatal("invalid command accepted", args)
		}
	}
}

func TestRunProfileBoundToCommand(t *testing.T) {
	const ref = "abcdef0123456789abcdef0123456789.1234567890abcdef1234567890abcdef"
	base := []string{"run", "local", "codex-app", "@current"}
	args := append(base, "--profile", ref)
	opts, ok := ParseRun(args)
	route := CommandRoute(args)
	if !ok || opts.Profile != ref || route == (Route{}) || route == CommandRoute(base) ||
		literalRoute("ReignHub agent run local codex-app '@current' --profile '"+ref+"'") != route ||
		literalRoute("ReignHub agent run local codex-app '@current' --profile "+ref[:64]+"0") == route {
		t.Fatal("profile must be bound to the active command, including its revision")
	}
	for _, flags := range [][]string{
		{"--profile", ref[:32]}, {"--profile", ref + "."}, {"--profile", " " + ref},
		{"--profile", ref, "--model", "other"}, {"--effort", "high", "--profile", ref},
		{"--profile", ref, "--profile", ref},
	} {
		if _, ok := ParseRun(append(base, flags...)); ok {
			t.Fatal("accepted invalid profile arguments", flags)
		}
	}
}

func TestQuickRunAndPlanProof(t *testing.T) {
	const ref = "abcdef0123456789abcdef0123456789.1234567890abcdef1234567890abcdef"
	const device = "https://relay.example|windows-host"
	for _, args := range [][]string{
		{"run", "--profile", ref},
		{"run", "--profile", ref, "--workspace", "auto"},
		{"run", "--profile", ref, "--workspace", "@device"},
		{"run", "--profile", ref, "--workspace", "@repo-0123456789abcdef,@repo-1234567890abcdef"},
		{"plan", "--profile", ref, "auto", device, "codex-app", "@device"},
	} {
		cmd := `& "C:\Apps\ReignHub.exe" agent '` + strings.Join(args, "' '") + "' | Out-String"
		route := CommandRoute(args)
		if route == (Route{}) || route != literalRoute(cmd) {
			t.Fatal("literal route lost", args)
		}
		if literalRoute(strings.ReplaceAll(cmd, ref, ref[:64]+"0")) == route {
			t.Fatal("accepted another revision")
		}
		if args[0] == "plan" && literalRoute(strings.ReplaceAll(cmd, device, "local")) == route {
			t.Fatal("accepted different second route")
		}
	}
	for _, args := range [][]string{
		{"run", "--profile"},
		{"run", "--profile", ref, "--effort", "low"},
		{"run", "--profile", ref, "--workspace", "/tmp"},
		{"run", "--profile", ref, "--workspace", "@repo-xyz"},
		{"plan", "--profile", ref, "auto"},
		{"plan", "--profile", "stale", "auto", device, "codex-app", "auto"},
		{"plan", "--profile", ref, "auto", device, "codex-app", "/tmp"},
		{"plan", "--profile", ref, "auto", device, "codex-app", "@repo-0123456789abcdef,@current"},
		{"plan", "--profile", ref, "auto", device, "codex-app", "auto", "extra"},
	} {
		if CommandRoute(args) != (Route{}) {
			t.Fatal("invalid command", args)
		}
	}
	long := []string{"plan"}
	for range MaxPlanNodes {
		long = append(long, "local", "codex-app", "auto")
	}
	if !ValidPlan(long) || literalRoute("ReignHub agent "+strings.Join(long, " ")) != CommandRoute(long) {
		t.Fatal("truncated plan")
	}
	if ValidPlan(append(long, "local", "pi", "auto")) {
		t.Fatal("oversized plan accepted")
	}
}

func TestDirectCommandRoute(t *testing.T) {
	const device = "https://relay.example:26330|mac-host"
	exec := CommandRoute([]string{"exec", device})
	push := CommandRoute([]string{"push", device, "/tmp/ReignHub.dmg", "~/Downloads/ReignHub.dmg"})
	if exec == (Route{}) || push == (Route{}) || exec == push {
		t.Fatal("Device Link commands need distinct routes")
	}
	for _, tc := range []struct {
		command string
		want    Route
	}{
		{`printf '%s' '{"argv":["pwd"]}' | "/Applications/ReignHub.app/Contents/MacOS/ReignHub" agent exec 'https://relay.example:26330|mac-host'`, exec},
		{`"/Applications/ReignHub.app/Contents/MacOS/ReignHub" agent exec 'https://relay.example:26330|mac-host' <<'EOF'`, exec},
		{`ReignHub agent push 'https://relay.example:26330|mac-host' '/tmp/ReignHub.dmg' '~/Downloads/ReignHub.dmg'`, push},
		{`ReignHub agent push 'https://relay.example:26330|mac-host' "$HOME"/x '~/Downloads/ReignHub.dmg'`, Route{}},
	} {
		if got := literalRoute(tc.command); got != tc.want {
			t.Errorf("unexpected route for %q", tc.command)
		}
	}
	for _, args := range [][]string{{"exec"}, {"exec", device, "extra"}, {"push", device, "/tmp/a"}, {"pull", device}} {
		if CommandRoute(args) != (Route{}) {
			t.Fatal("invalid Device Link command", args)
		}
	}
}
