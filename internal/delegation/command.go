package delegation

import (
	"context"
	"crypto/sha256"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

// Route is a fingerprint of the command arguments. Never retain a shell
// script or task text to establish a parent link.
type Route [sha256.Size]byte

// RunOptions is parsed identically for the CLI, listener and live command.
type RunOptions struct{ Model, Effort, Profile string }

const MaxPlanNodes = 12

func validWorkspace(value string) bool {
	switch value {
	case "auto", "@current", "@device":
		return true
	}
	for selector := range strings.SplitSeq(value, ",") {
		key, ok := strings.CutPrefix(selector, "@repo-")
		if !ok || len(key) != 16 {
			return false
		}
		for _, c := range key {
			if !(c >= 'a' && c <= 'f' || c >= '0' && c <= '9') {
				return false
			}
		}
	}
	return true
}

// Only routing data travels in argv. Bind every node to its position in the
// live command, including the immutable revision of each selected profile.
func ValidPlan(args []string) bool {
	if len(args) < 7 || len(args) > 1+MaxPlanNodes*3 || len(args)%3 != 1 || args[0] != "plan" {
		return false
	}
	for i := 1; i < len(args); i += 3 {
		if !validWorkspace(args[i+2]) {
			return false
		}
		if args[i] == "--profile" {
			if !swarm.ValidRoute(args[i+1]) {
				return false
			}
		} else if strings.TrimSpace(args[i]) == "" || strings.TrimSpace(args[i+1]) == "" || strings.HasPrefix(args[i], "--") || strings.HasPrefix(args[i+1], "--") {
			return false
		}
	}
	return true
}

func ParseRun(args []string) (RunOptions, bool) {
	var opts RunOptions
	if len(args) >= 2 && args[0] == "run" && args[1] == "--profile" {
		if len(args) != 3 && (len(args) != 5 || args[3] != "--workspace" || !validWorkspace(args[4])) || !swarm.ValidRoute(args[2]) {
			return opts, false
		}
		opts.Profile = args[2]
		return opts, true
	}
	if len(args) < 4 || len(args) > 8 || len(args)%2 != 0 || args[0] != "run" {
		return opts, false
	}
	for i := 4; i < len(args); i += 2 {
		value := strings.TrimSpace(args[i+1])
		if value == "" || strings.HasPrefix(value, "--") {
			return RunOptions{}, false
		}
		switch {
		case args[i] == "--profile" && len(args) == 6 && swarm.ValidRoute(args[i+1]):
			opts.Profile = args[i+1]
		case args[i] == "--model" && opts.Model == "":
			opts.Model = value
		case args[i] == "--effort" && opts.Effort == "":
			opts.Effort = value
		default:
			return RunOptions{}, false
		}
	}
	return opts, true
}

func Continuation(args []string) bool {
	return len(args) == 2 && (args[0] == "retry" || args[0] == "followup") && args[1] != ""
}

// Direct reports Device Link commands. Their stdin carries the exec argv.
func Direct(args []string) bool {
	return len(args) == 2 && args[0] == "exec" || len(args) == 4 && (args[0] == "push" || args[0] == "pull")
}

func CommandRoute(args []string) Route {
	if _, ok := ParseRun(args); ok || ValidPlan(args) || Continuation(args) || len(args) == 3 && args[0] == "match" || Direct(args) {
		return sha256.Sum256([]byte(strings.Join(args, "\x00")))
	}
	return Route{}
}

func ActiveRoute(item provider.Item) Route {
	if item.Type != "commandExecution" || item.Role != "tool" || (item.Status != "inProgress" && item.Status != "running") {
		return Route{}
	}
	for _, a := range item.Activities {
		if a.Kind != "command" || !strings.Contains(a.Detail, "agent") {
			continue
		}
		if route := literalRoute(a.Detail); route != (Route{}) {
			return route
		}
	}
	return Route{}
}

// Codex reports a command line, while the listener receives argv. A remote
// device ID contains a literal '|' inside quotes. Only an unquoted operator
// separates commands. Read literal arguments without evaluating shell code.
func literalRoute(line string) Route {
	const operators = "|;&<>\r\n"
	var words [3 + MaxPlanNodes*3]string // executable, agent, plan and destination triples
	n := 0
	route := func() Route {
		if n < 4 || n > len(words) || words[1] != "agent" {
			return Route{}
		}
		name := strings.ReplaceAll(words[0], "\\", "/")
		name = name[strings.LastIndexByte(name, '/')+1:]
		if !strings.EqualFold(name, "ReignHub") && !strings.EqualFold(name, "ReignHub.exe") {
			return Route{}
		}
		return CommandRoute(words[2:n])
	}
	for len(line) > 0 {
		line = strings.TrimLeft(line, " \t")
		if line == "" {
			break
		}
		if strings.IndexByte(operators, line[0]) >= 0 {
			if r := route(); r != (Route{}) {
				return r
			}
			n, line = 0, line[1:]
			continue
		}
		var word string
		if q := line[0]; q == '\'' || q == '"' {
			end := strings.IndexByte(line[1:], q)
			if end < 0 {
				return Route{}
			}
			word, line = line[1:1+end], line[2+end:]
		} else {
			end := strings.IndexAny(line, " \t\"'"+operators)
			if end < 0 {
				end = len(line)
			}
			word, line = line[:end], line[end:]
		}
		if line != "" && strings.IndexByte(" \t"+operators, line[0]) < 0 {
			// A concatenated or escaped argument cannot prove a literal route.
			n = len(words) + 1
		}
		if n < len(words) {
			words[n] = word
		}
		n++
	}
	return route()
}

type commandCheckKey struct{}

// CommandCheck travels only through the synchronous in-process transcript
// read. Its result is never serialized or attached to stored history.
type CommandCheck struct {
	Session      string
	Route        Route
	VerifiedTurn string
}

func WithCommandCheck(ctx context.Context, check *CommandCheck) context.Context {
	return context.WithValue(ctx, commandCheckKey{}, check)
}

func CheckFor(ctx context.Context) *CommandCheck {
	check, _ := ctx.Value(commandCheckKey{}).(*CommandCheck)
	return check
}
