// Package agentcli exposes a small, user-scoped local interface to the running controller.
package agentcli

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/monkeyWie/reignhub/internal/delegation"
)

const promptLimit = 64 << 10
const requestLimit = 512 << 10
const responseLimit = 1 << 20
const timeout = 45 * time.Second

var commands = map[string]int{"exec": 1, "push": 3, "pull": 3, "discover": 0, "devices": 0, "agents": 1, "models": 2, "projects": 2, "match": 2, "run": 3, "retry": 1, "followup": 1, "wait": 1, "status": 1, "cancel": 1, "activity": 0, "fetch": 2}

type request struct {
	Args           []string
	Prompt         string
	Origin, Thread string
}
type response struct {
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

func (r request) valid() bool {
	if len(r.Args) == 0 {
		return false
	}
	n, ok := commands[r.Args[0]]
	if r.Args[0] == "plan" {
		if !delegation.ValidPlan(r.Args) {
			return false
		}
	} else if r.Args[0] == "wait" && len(r.Args) > 1 && r.Args[1] == "--any" {
		if len(r.Args) < 4 || len(r.Args) > 34 {
			return false
		}
		seen := map[string]bool{}
		for _, id := range r.Args[2:] {
			if strings.TrimSpace(id) == "" || strings.HasPrefix(id, "--") || seen[id] {
				return false
			}
			seen[id] = true
		}
	} else if r.Args[0] == "run" {
		if _, valid := delegation.ParseRun(r.Args); !valid {
			return false
		}
	} else if !ok || len(r.Args) != n+1 {
		return false
	}
	for i, a := range r.Args[1:] {
		limit := 1024
		if directCommand(r.Args[0]) && i > 0 {
			limit = 8192
		}
		if (r.Args[0] == "run" && (i == 2 || i == 3 && r.Args[1] == "--profile") || r.Args[0] == "plan" && i%3 == 2) && strings.HasPrefix(a, repoPrefix) {
			limit = 8192
		}
		if a == "" || len(a) > limit || strings.ContainsRune(a, 0) {
			return false
		}
	}
	// Device Link carries the caller's origin only to place its status in the
	// conversation. An unverified origin never blocks or changes the operation.
	if directCommand(r.Args[0]) {
		if len(r.Origin) > 4096 || len(r.Thread) > 512 {
			return false
		}
		if r.Args[0] == "exec" {
			return len(r.Prompt) <= promptLimit && len(r.Prompt) > 0 && utf8.ValidString(r.Prompt)
		}
		return r.Prompt == ""
	}
	if r.Args[0] != "plan" && r.Args[0] != "run" && r.Args[0] != "match" && !delegation.Continuation(r.Args) {
		return r.Prompt == "" && r.Origin == "" && r.Thread == ""
	}
	if len(r.Origin) > 4096 || len(r.Thread) > 512 {
		return false
	}
	if r.Args[0] == "match" || r.Args[0] == "retry" {
		return r.Prompt == ""
	}
	return strings.TrimSpace(r.Prompt) != "" && len(r.Prompt) <= promptLimit && utf8.ValidString(r.Prompt)
}

// Run returns before NSGo acquires its single-instance lock or opens a window.
func Run(args []string, in io.Reader, out io.Writer) int {
	r := execute(args, in)
	if json.NewEncoder(out).Encode(r) != nil || r.Error != "" {
		return 1
	}
	return 0
}
func execute(args []string, in io.Reader) response {
	if len(args) == 0 || len(args) == 1 && (args[0] == "--help" || args[0] == "help") {
		return response{Result: []string{
			"exec DEVICE < command.json (Device Link, argv array and optional absolute cwd)", "push DEVICE LOCAL_FILE REMOTE_FILE", "pull DEVICE REMOTE_FILE LOCAL_FILE",
			"discover (connected devices with available Agents)", "devices", "agents DEVICE", "models DEVICE AGENT", "projects DEVICE AGENT",
			"match DEVICE AGENT (read-only remote matches for the verified parent workspace)",
			"run --profile PROFILE_REF [--workspace auto|@current|@device|SELECTOR] < prompt.txt (defaults to auto)",
			"run DEVICE AGENT auto < prompt.txt (exact current workspace, one command)",
			"plan DEVICE AGENT WORKSPACE DEVICE AGENT WORKSPACE ... < plan.json (2-12 routes, each may also be --profile PROFILE_REF WORKSPACE, auto selects current workspace)",
			`plan.json = {"nodes":[{"id":"design","title":"Design","prompt":"Design a patch"},{"id":"code","title":"Implement","dependsOn":["design"],"prompt":"Implement the design"}]}`,
			"wait --any TASK TASK ... (2-32 distinct IDs, returns the first ready task)",
			"run DEVICE AGENT SELECTOR[,SELECTOR...] < prompt.txt (matched repositories, primary first)",
			"run DEVICE AGENT PROJECT [--model ID_OR_NAME] [--effort LEVEL] < prompt.txt (all run forms, exact model, nearest lower supported effort or Agent default)",
			"run DEVICE AGENT PROJECT --profile PROFILE_REF < prompt.txt (all run forms, verified parent, selected profile replaces --model and --effort)",
			"run DEVICE AGENT '@current' < prompt.txt (verified working directory)",
			"run DEVICE AGENT '@device' < prompt.txt (independent verification when no project is needed)",
			"retry TASK (resume a failed or interrupted task)", "followup TASK < prompt.txt (continue the same conversation)", "wait TASK", "status TASK", "fetch TASK ATTACHMENT (retrieve a verified local copy)", "cancel TASK", "activity (running tasks and waiters)", "install-skill", "uninstall-skill",
		}}
	}
	if len(args) == 1 && (args[0] == "install-skill" || args[0] == "uninstall-skill") {
		path, err := syncSkills(args[0] == "install-skill")
		if err != nil {
			return response{Error: "Could not update every ReignHub Skill entry. Check permissions and existing files."}
		}
		return response{Result: path}
	}
	r := request{Args: args}
	if _, run := delegation.ParseRun(args); run || delegation.ValidPlan(args) || len(args) == 2 && (args[0] == "exec" || args[0] == "followup") {
		data, err := io.ReadAll(io.LimitReader(in, promptLimit+1))
		if err != nil || len(data) > promptLimit {
			return response{Error: "Provide a task of at most 64 KiB on stdin."}
		}
		r.Prompt = string(data)
	}
	if args[0] == "plan" || args[0] == "run" || args[0] == "match" || delegation.Continuation(args) || delegation.Direct(args) {
		r.Origin = os.Getenv(delegation.Environment)
		if r.Origin == "" {
			r.Thread = os.Getenv("CODEX_THREAD_ID")
		}
	}
	if !r.valid() {
		return response{Error: "Invalid command or missing task on stdin. See ReignHub agent --help."}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, err := dial(ctx)
	if err != nil {
		return response{Error: "Start ReignHub on this computer and check its local connection."}
	}
	defer conn.Close()
	return exchange(conn, r)
}

func taskReadError(id, message string) response {
	return response{Result: map[string]string{"task": id}, Error: message}
}

func exchange(conn net.Conn, r request) response {
	budget := timeout
	if directCommand(r.Args[0]) || r.Args[0] == "wait" || r.Args[0] == "fetch" {
		budget = taskLifetime
	}
	_ = conn.SetDeadline(time.Now().Add(budget + 3*time.Second))
	var reply response
	if json.NewEncoder(conn).Encode(r) != nil || json.NewDecoder(io.LimitReader(conn, responseLimit)).Decode(&reply) != nil {
		switch r.Args[0] {
		case "plan", "run", "retry", "followup", "cancel", "exec", "push", "pull":
			return response{Error: "No confirmed result. Check ReignHub before submitting any further changes."}
		case "wait", "status", "fetch":
			if r.Args[0] == "wait" && r.Args[1] == "--any" {
				return waitAnyReadError(r.Args[2:], "Connection lost. Resume waiting on these same task IDs. Do not resubmit.")
			}
			return taskReadError(r.Args[1], "Lost connection to ReignHub while reading the task. Once reconnected, use agent wait TASK with the original task ID. Do not resubmit.")
		default:
			return response{Error: "Lost connection to ReignHub. Check that the app is running."}
		}
	}
	return reply
}
