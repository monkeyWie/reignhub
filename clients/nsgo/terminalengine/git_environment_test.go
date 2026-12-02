//go:build (darwin && !ios) || windows || (linux && !android)

package terminalengine

import (
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestGitConfigSurvivesWindowLaunch(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is not installed")
	}
	const key = "fixture.values"
	const special = "a'b! =x\n第二行\\end"
	t.Setenv("GIT_CONFIG_COUNT", "4")
	for i, value := range []string{"first", "", special, ""} {
		slot := strconv.Itoa(i)
		t.Setenv("GIT_CONFIG_KEY_"+slot, key)
		t.Setenv("GIT_CONFIG_VALUE_"+slot, value)
	}
	t.Setenv("GIT_CONFIG_PARAMETERS", "'fixture.values'='last'")
	dir := t.TempDir()
	run := func(gitArgs ...string) []byte {
		t.Helper()
		cmd := exec.Command(git, gitArgs...)
		cmd.Dir = dir
		// Simulate the window launcher dropping empty values from the PTY's
		// environment after the terminal has applied its overrides.
		cmd.Env = slices.DeleteFunc(append(os.Environ(), gitConfigEnvironment(os.LookupEnv)...), func(kv string) bool {
			_, value, _ := strings.Cut(kv, "=")
			return value == ""
		})
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s failed: %s", gitArgs[0], out)
		}
		return out
	}
	run("init", "-q")
	if got := strings.TrimSpace(string(run("rev-parse", "--is-inside-work-tree"))); got != "true" {
		t.Fatal("repository scan", got)
	}
	want := strings.Join([]string{"first", "", special, "", "last", "cli", ""}, "\x00")
	if got := string(run("-c", "fixture.values=cli", "config", "--null", "--get-all", key)); got != want {
		t.Fatalf("effective Git values changed: %q", got)
	}
}

func TestGitConfigEnvironmentOnlyAdaptsCompleteGroupsWithEmptyValues(t *testing.T) {
	env := map[string]string{"GIT_CONFIG_COUNT": "2", "GIT_CONFIG_KEY_0": "fixture.first", "GIT_CONFIG_VALUE_0": "", "GIT_CONFIG_KEY_1": "fixture.second"}
	lookup := func(key string) (string, bool) { v, ok := env[key]; return v, ok }
	if got := gitConfigEnvironment(lookup); got != nil {
		t.Fatal("invented a value for an incomplete group")
	}
	env["GIT_CONFIG_VALUE_0"], env["GIT_CONFIG_VALUE_1"] = "first", "second"
	if got := gitConfigEnvironment(lookup); got != nil {
		t.Fatal("rewrote a group with no empty values")
	}
}
