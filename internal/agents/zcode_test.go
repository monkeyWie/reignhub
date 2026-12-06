package agents

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// The fixture is a real subprocess speaking the ZCode Protocol. Marker files in
// its directory select behaviors and record files keep what the host answered,
// so a test asserts on the wire itself rather than on an in-process mock.
func serveZCodeFixture() {
	type wire struct {
		ID     json.RawMessage `json:"id,omitempty"`
		Method string          `json:"method,omitempty"`
		Params any             `json:"params,omitempty"`
		Result any             `json:"result,omitempty"`
		Error  any             `json:"error,omitempty"`
	}
	type message map[string]json.RawMessage
	store := os.Getenv("REIGN_ZCODE_FIXTURE_DIR")
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 64<<10), 1<<20)
	out := json.NewEncoder(os.Stdout)
	path := func(name string) string { return filepath.Join(store, name) }
	fail := func() { os.Exit(2) }
	send := func(m wire) {
		if out.Encode(m) != nil {
			fail()
		}
	}
	read := func() message {
		for in.Scan() {
			var msg message
			if json.Unmarshal(in.Bytes(), &msg) == nil {
				return msg
			}
		}
		fail()
		return nil
	}
	text := func(raw json.RawMessage) string { return strings.Trim(string(raw), `"`) }
	mark := func(name string) bool { _, err := os.Stat(path(name)); return err == nil }
	count := func(name string) {
		f, err := os.OpenFile(path(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			fail()
		}
		_, _ = f.WriteString("x\n")
		_ = f.Close()
	}
	lines := func(name string) int {
		data, _ := os.ReadFile(path(name))
		return strings.Count(string(data), "x\n")
	}
	// Records are replaced atomically: several fixture processes share the store.
	record := func(name string, value any) {
		data, err := json.Marshal(value)
		if err != nil {
			fail()
		}
		tmp := path(fmt.Sprintf("%s.%d.tmp", name, os.Getpid()))
		if os.WriteFile(tmp, data, 0600) != nil || os.Rename(tmp, path(name)) != nil {
			fail()
		}
	}
	// ask issues a server request and waits for the host's answer on the stream.
	ask := func(requestID, method string, params any) json.RawMessage {
		send(wire{ID: json.RawMessage(`"` + requestID + `"`), Method: method, Params: params})
		msg := read()
		if text(msg["id"]) != requestID || msg["error"] != nil {
			fail()
		}
		return msg["result"]
	}
	row := func(id, status string) map[string]any {
		return map[string]any{"sessionId": id, "status": status, "sessionKind": "interactive", "title": "Desk", "updatedAt": 42, "workspace": map[string]string{"workspacePath": "/tmp"}}
	}

	var native, selected string
	account := false // the overlay declared an entitled account
	seq := 0
	event := func(typ string, payload any) {
		seq++
		send(wire{Method: "session/event", Params: map[string]any{"sessionId": native, "seq": seq, "type": typ, "payload": payload}})
	}
	// finish plays the rest of an accepted turn.
	finish := func() {
		if mark("runtime-cancelled") {
			event("turn.completed", map[string]string{"resultType": "cancelled"})
			os.Exit(0)
		}
		if mark("missing-model") {
			event("turn.failed", map[string]any{"error": map[string]any{"message": "private fixture", "underlyingErrorMessage": "Select a model before continuing"}, "turnPhase": "model"})
			return
		}
		event("tool.updated", map[string]any{"kind": "scheduled", "toolCallId": "call_1", "toolName": "Bash", "input": map[string]string{"command": "ls -la"}})
		event("tool.updated", map[string]any{"kind": "started", "toolCallId": "call_1"})
		event("tool.updated", map[string]any{"kind": "result", "toolCallId": "call_1", "duration": 1})
		// A nested sub-agent's call belongs to the agent card that owns it.
		event("tool.updated", map[string]any{"kind": "scheduled", "toolCallId": "call_nested", "toolName": "Read", "source": "subagent", "input": map[string]string{"file_path": "/private"}})
		event("model.streaming", map[string]string{"kind": "text_delta", "delta": "你好"})
		if mark("drop-after-send") {
			os.Exit(0) // accepted, then the executor is gone: only the reply is unknown
		}
		if mark("stops") {
			// The turn ends only after the host insisted three times.
			for seen := 0; seen < 3; {
				msg := read()
				if text(msg["method"]) != "session/stop" {
					fail()
				}
				count("stop-count")
				send(wire{ID: msg["id"], Result: map[string]any{}})
				seen++
			}
		}
		count("history-" + native)
		event("turn.completed", map[string]any{"resultType": "success", "response": "你好", "tokenCount": 1, "toolCallCount": 1, "duration": 1})
	}

	for in.Scan() {
		var msg message
		if json.Unmarshal(in.Bytes(), &msg) != nil {
			fail()
		}
		method := text(msg["method"])
		if method == "" {
			// The host answered the pending permission request.
			var result struct{ Decision string }
			if text(msg["id"]) != "perm" || msg["error"] != nil || json.Unmarshal(msg["result"], &result) != nil || result.Decision != "allow" {
				fail()
			}
			count("allowed")
			finish()
			continue
		}
		id := msg["id"]
		var params struct {
			SessionID   string          `json:"sessionId"`
			SessionIDs  []string        `json:"sessionIds"`
			Direction   string          `json:"direction"`
			Persistence string          `json:"persistence"`
			Content     string          `json:"content"`
			Model       json.RawMessage `json:"model"`
			Mode        string          `json:"mode"`
		}
		if json.Unmarshal(msg["params"], &params) != nil {
			fail()
		}
		switch method {
		case "session/list":
			status := "idle"
			if mark("busy") || mark("busy-late") && len(params.SessionIDs) == 1 && lines("lookups") > 0 {
				status = "running"
			}
			rows := []any{}
			switch len(params.SessionIDs) {
			case 0:
				rows = append(rows, row("external", status))
			case 1:
				count("lookups")
				rows = append(rows, row(params.SessionIDs[0], status))
			default:
				fail()
			}
			send(wire{ID: id, Result: map[string]any{"sessions": rows}})
		case "session/messages":
			if params.Direction != "forward" {
				fail()
			}
			rows := []any{}
			add := func(messageID, role, body, parent string) {
				rows = append(rows, map[string]any{"info": map[string]any{"role": role, "sessionId": params.SessionID, "messageId": messageID, "parentMessageId": parent}, "parts": []any{map[string]string{"type": "reasoning", "text": "private"}, map[string]string{"type": "text", "text": body}}})
			}
			if params.SessionID == "external" {
				add("first", "user", "displayed", "")
			}
			if mark("failed-history") {
				rows = append(rows, map[string]any{"info": map[string]any{"messageId": "failed-answer", "parentMessageId": "first", "role": "assistant", "sessionId": params.SessionID, "error": map[string]any{"name": "AiSdkModelAdapterError", "data": map[string]any{"code": "model_request_failed", "message": "private diagnostic: project_token_login_expired"}}}})
			}
			if lines("history-"+params.SessionID) > 0 {
				add("u", "user", "fixture prompt", "")
				add("a", "assistant", "你好", "u")
			}
			rows = append(rows, map[string]any{"info": map[string]any{"role": "user", "sessionId": params.SessionID, "messageId": "system", "synthetic": true}, "parts": []any{map[string]string{"type": "text", "text": "private"}}})
			send(wire{ID: id, Result: map[string]any{"messages": rows}})
		case "session/create", "session/resume":
			if mark("busy-late") {
				fail() // a read-only conversation is never activated
			}
			native = params.SessionID
			if native == "" {
				if method != "session/create" || params.Persistence != "deferred" {
					fail()
				}
				native = "owned"
			}
			raw := ask("prefs", "session/requestRuntimePreferences", map[string]any{"sessionId": native, "scope": "runtime-materialization"})
			var preferences map[string]any
			if json.Unmarshal(raw, &preferences) != nil {
				fail()
			}
			_, background := preferences["agentAlwaysBackgroundEnabled"]
			_, memory := preferences["memoryEnabled"]
			if preferences["nativeSearchEnhancementsEnabled"] != false || preferences["askUserQuestionAutoResolutionEnabled"] != false || background && mark("strict-old") || background && mark("strict-ancient") || memory && mark("strict-ancient") {
				count("create-rejected")
				send(wire{ID: id, Error: map[string]any{"code": -32603, "message": "Invalid params", "data": map[string]any{"name": "ZodError", "stack": `ZodError: [{"code": "unrecognized_keys", "keys": ["x"], "message": "Unrecognized key"}]`}}})
				continue
			}
			record("preferences.json", preferences)
			record("mcp-auth.json", ask("mcp", "interaction/requestOfficialMcpAuthHeaders", map[string]any{"requestId": "mcp", "pluginId": "fixture", "mcpKey": "k", "targetOrigin": "https://example.invalid", "workspace": map[string]string{"workspacePath": "/tmp"}}))
			available := []any{map[string]any{"ref": map[string]string{"providerId": "personal", "modelId": "p1"}, "label": "P1", "properties": map[string]string{}}}
			if account {
				available = append(available,
					map[string]any{"ref": map[string]string{"providerId": "account:zai-individual-coding-plan", "modelId": "GLM-X"}, "label": "GLM-X", "providerLabel": "Z.AI", "properties": map[string]string{}},
					map[string]any{"ref": map[string]string{"providerId": "account:zai-individual-coding-plan", "modelId": "GLM-OLD"}, "label": "GLM-OLD", "disabledReason": "retired", "properties": map[string]string{}})
			}
			var current any
			if selected != "" {
				current = json.RawMessage(selected)
			}
			status := "idle"
			if method == "session/resume" && mark("busy-on-resume") {
				status = "running"
			}
			send(wire{ID: id, Result: map[string]any{
				"protocol": map[string]any{"name": "ZCode Protocol", "version": 1},
				"session":  map[string]any{"sessionId": native, "mode": "build", "sessionKind": "interactive", "status": status},
				"settings": map[string]any{"model": map[string]any{"available": available, "current": current}},
			}})
		case "session/setMode":
			if params.SessionID != native || params.Mode != "edit" {
				fail()
			}
			send(wire{ID: id, Result: map[string]any{"session": map[string]string{"sessionId": native, "mode": params.Mode}}})
		case "session/setModel":
			selected = string(params.Model)
			if !account || !strings.Contains(selected, "GLM-X") {
				fail() // the fixture only knows models its overlay declared
			}
			send(wire{ID: id, Result: map[string]any{"session": map[string]any{"sessionId": native}, "settings": map[string]any{"model": map[string]any{"current": json.RawMessage(selected)}}}})
		case "session/close", "session/subscribe", "session/stop":
			send(wire{ID: id, Result: map[string]any{}})
		case "session/send":
			if native == "" || params.SessionID != native {
				fail()
			}
			count("send-count")
			record("send-content", params.Content)
			switch {
			case mark("drop-send"):
				os.Exit(0) // no acknowledgement ever arrives
			case mark("missing-accepted"):
				send(wire{ID: id, Result: map[string]any{}})
				continue
			case mark("refuse-busy"):
				send(wire{ID: id, Error: map[string]any{"code": -32010, "message": "A prompt is already running for this session"}})
				continue
			}
			send(wire{ID: id, Result: map[string]bool{"accepted": true}})
			if mark("ask-cipher") {
				record("cipher.json", ask("cipher", "interaction/requestCredentialCipher", map[string]string{"requestId": "c1", "operation": "decrypt", "value": "enc:v2:os:opaque"}))
			}
			if mark("ask-headers") {
				answer := ask("headers", "interaction/requestProviderRuntimeHeaders", map[string]any{"requestId": "rh", "sessionId": native, "providerId": "account:zai-individual-coding-plan", "modelSelection": map[string]string{"providerId": "account:zai-individual-coding-plan", "modelId": "GLM-X"}, "workspace": map[string]string{"workspacePath": "/tmp"}, "reason": "model-request"})
				record("runtime-headers.json", answer)
				var applied struct{ HeadersApplied bool }
				if json.Unmarshal(answer, &applied) != nil || applied.HeadersApplied != mark("headers-accepted") {
					fail()
				}
				if !applied.HeadersApplied {
					// Without a credential the model request fails; the runtime
					// repeats the host's reason in its own wording.
					var refusal struct{ ErrorMessage string }
					_ = json.Unmarshal(answer, &refusal)
					event("turn.failed", map[string]any{"error": map[string]any{"code": -32031, "message": "Account request credential unavailable", "underlyingErrorMessage": refusal.ErrorMessage}})
					continue
				}
			}
			switch {
			case mark("question"):
				record("user-input.json", ask("askq", "interaction/requestUserInput", map[string]any{"requestId": "askq", "sessionId": native, "toolName": "AskUserQuestion", "schema": map[string]string{"toolName": "AskUserQuestion"}, "questions": []any{map[string]any{"question": "Which?", "header": "Pick", "options": []any{map[string]string{"label": "A", "value": "A", "description": "first"}, map[string]string{"label": "B", "value": "B"}}}}}))
			case mark("plan"):
				record("plan.json", ask("askq", "interaction/requestUserInput", map[string]any{"requestId": "askq", "sessionId": native, "toolName": "ExitPlanMode", "schema": map[string]string{"interaction": "plan_approval"}, "questions": []any{map[string]any{"question": "Review this implementation plan.", "header": "Plan", "options": []any{map[string]string{"label": "Approve", "value": "approve"}}}}}))
			default:
				// The permission answer arrives on a later iteration of this loop.
				send(wire{ID: json.RawMessage(`"perm"`), Method: "interaction/requestPermission", Params: map[string]any{"sessionId": native, "toolName": "Edit", "options": []any{map[string]string{"optionId": "allow_once", "kind": "allow_once", "name": "Allow once"}, map[string]string{"optionId": "allow_project", "kind": "allow_always", "name": "Always allow"}, map[string]string{"optionId": "deny", "kind": "deny", "name": "Deny"}}}})
				continue
			}
			finish()
		case "provider/updateAccountConfig":
			if mark("legacy-account") {
				send(wire{ID: id, Error: map[string]any{"code": -32601, "message": "Method not found"}})
				continue
			}
			var overlay struct {
				Revision, BasedOnZCodeBuiltinRevision string
				Providers                             map[string]struct {
					BuiltinModelIds []string
					Access          struct {
						Type     string
						Entitled bool
					}
				}
				States map[string]struct {
					Availability      string
					Entitled, Current bool
				}
			}
			if json.Unmarshal(msg["params"], &overlay) != nil {
				fail()
			}
			record("account-config.json", map[string]any{"revision": overlay.Revision, "basedOn": overlay.BasedOnZCodeBuiltinRevision, "providers": overlay.Providers, "states": overlay.States})
			count("account-pushes")
			account = false
			for _, p := range overlay.Providers {
				account = account || p.Access.Entitled
			}
			send(wire{ID: id, Result: map[string]any{"receivedRevision": overlay.Revision, "providerCount": len(overlay.Providers), "status": "received"}})
		default:
			fail()
		}
	}
	os.Exit(0)
}

// zcodeFixture keeps every ZCode input the adapter reads inside a temporary
// directory, so a test never touches the developer's own login or sessions.
type zcodeFixture struct {
	t     *testing.T
	p     *Provider
	dir   string // fixture markers and records
	data  string // ZCODE_DATA_BASE_DIR
	v2    string
	table string
}

func newZCodeFixture(t *testing.T, markers ...string) *zcodeFixture {
	t.Helper()
	root := t.TempDir()
	f := &zcodeFixture{t: t, dir: filepath.Join(root, "fixture"), data: filepath.Join(root, "data")}
	f.v2 = filepath.Join(f.data, ".zcode", "v2")
	f.table = filepath.Join(root, "table", zcodeBuiltinFile)
	for _, dir := range []string{f.dir, f.v2, filepath.Dir(f.table)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	f.write(f.table, `{"revision":9,"config":{"providerConfigRules":{"providerRules":[
		{"providerId":"account:zai-individual-coding-plan","config":{"access":{"type":"zhipu-account","mode":"individual-coding-plan","accountType":"zai"},"builtinModelIds":["GLM-X"]}},
		{"providerId":"account:zai-offpeak-idle-plan","config":{"access":{"type":"zhipu-account","mode":"off-peak","accountType":"zai"},"builtinModelIds":["GLM-X"]}},
		{"providerId":"account:zai-start-plan","config":{"access":{"type":"zhipu-account","mode":"start-plan","accountType":"zai"},"builtinModelIds":["GLM-S"]}},
		{"providerId":"account:bigmodel-individual-coding-plan","config":{"access":{"type":"zhipu-account","mode":"individual-coding-plan","accountType":"bigmodel"},"builtinModelIds":["GLM-X"]}},
		{"providerId":"personal","config":{"access":{"type":"api-key"},"builtinModelIds":["p1"]}}]}}}`)
	f.write(filepath.Join(f.v2, "setting.json"), `{"providerFamilyConnectionSelections":{"zai":{"kind":"individual-coding-plan"}},"memoryEnabled":true}`)
	f.write(filepath.Join(f.v2, "credentials.json"), `{"oauth:zai:access_token":"enc:v2:os:opaque","zcodejwttoken":"enc:v2:os:opaque"}`)
	f.write(filepath.Join(f.v2, "provider_config.json"), `{"config":{"providerConfigRules":{"providerRules":[]}}}`)
	for _, marker := range markers {
		if marker != "" {
			f.write(filepath.Join(f.dir, marker), "")
		}
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f.p = New(context.Background(), "zcode-test", config.Agent{Name: "Fixture", Protocol: "zcode", Command: exe, Args: []string{"-test.run=TestAgentProcessFixture", "--"}, Env: map[string]string{
		"REIGN_AGENT_FIXTURE": "zcode", "REIGN_ZCODE_FIXTURE_DIR": f.dir,
		zcodeDataDirEnv: f.data, zcodeBuiltinEnv: f.table, zcodePersonalEnv: filepath.Join(f.v2, "provider_config.json"),
	}}, root, nil)
	t.Cleanup(func() { _ = f.p.Close() })
	return f
}
func startZCodeFixture(t *testing.T, markers ...string) *zcodeFixture {
	t.Helper()
	f := newZCodeFixture(t, markers...)
	if err := f.p.Start(f.ctx()); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *zcodeFixture) write(path, body string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		f.t.Fatal(err)
	}
}
func (f *zcodeFixture) ctx() context.Context {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	f.t.Cleanup(cancel)
	return ctx
}
func (f *zcodeFixture) unmark(name string) {
	f.t.Helper()
	if err := os.Remove(filepath.Join(f.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		f.t.Fatal(err)
	}
}
func (f *zcodeFixture) count(name string) int {
	data, _ := os.ReadFile(filepath.Join(f.dir, name))
	return strings.Count(string(data), "x\n")
}

// record waits until the fixture wrote a record and decodes it.
func (f *zcodeFixture) record(name string, out any) {
	f.t.Helper()
	eventually(f.t, func() bool {
		data, err := os.ReadFile(filepath.Join(f.dir, name))
		return err == nil && json.Unmarshal(data, out) == nil
	})
}

// directory returns the single discovered native conversation.
func (f *zcodeFixture) directory() string {
	f.t.Helper()
	page, err := f.p.Sessions(f.ctx(), "")
	if err != nil || len(page.Sessions) != 1 {
		f.t.Fatalf("fixture directory: %v %v", err, page)
	}
	return page.Sessions[0].ID
}
func (f *zcodeFixture) models() ([]provider.Model, error) {
	return f.p.ProjectModels(f.ctx(), f.t.TempDir())
}
func (f *zcodeFixture) turn(id string) []provider.Turn {
	f.t.Helper()
	tr, err := f.p.Transcript(f.ctx(), id, "")
	if err != nil {
		f.t.Fatal(err)
	}
	return tr.Turns
}

// approve grants the one pending permission, as "Accept" does in the controller.
func (f *zcodeFixture) approve(ctx context.Context) {
	f.t.Helper()
	eventually(f.t, func() bool { return len(f.p.Approvals()) == 1 })
	if err := f.p.Decide(ctx, f.p.Approvals()[0].ID, provider.Decision{Decision: "allow_once"}); err != nil {
		f.t.Fatal(err)
	}
}

// settled waits until the last turn reached a status and returns it.
func (f *zcodeFixture) settled(id, status string) provider.Turn {
	f.t.Helper()
	var turns []provider.Turn
	eventually(f.t, func() bool {
		turns = f.turn(id)
		return len(turns) > 0 && turns[len(turns)-1].Status == status
	})
	return turns[len(turns)-1]
}

func TestZCodeAccountOverlay(t *testing.T) {
	f := startZCodeFixture(t)
	type rule struct {
		BuiltinModelIds []string
		Access          struct {
			Type     string
			Entitled bool
		}
	}
	var pushed struct {
		Revision, BasedOn string
		Providers         map[string]rule
		States            map[string]struct {
			Availability      string
			Entitled, Current bool
		}
	}
	f.record("account-config.json", &pushed)
	// The revision names the exact table this runtime boots from.
	sum := sha256.Sum256([]byte(f.table))
	if pushed.BasedOn != fmt.Sprintf("zcode-builtin:9:%x", sum) || !strings.HasPrefix(pushed.Revision, "account:reignhub:") || len(pushed.Providers) != 4 {
		t.Fatalf("overlay %q %q %d providers", pushed.Revision, pushed.BasedOn, len(pushed.Providers))
	}
	// Only the family recorded as connected and logged in is entitled, and its
	// idle-plan entry follows the paid plan.
	for id, p := range pushed.Providers {
		want := id == "account:zai-individual-coding-plan" || id == "account:zai-offpeak-idle-plan"
		state := pushed.States[id]
		if p.Access.Entitled != want || p.Access.Type != "zhipu-account" || state.Entitled != want || state.Current != want || len(p.BuiltinModelIds) != 1 {
			t.Fatalf("provider %s: %+v %+v", id, p, state)
		}
	}
	models, err := f.models()
	if err != nil || len(models) != 2 || models[0].ID != `{"providerId":"personal","modelId":"p1"}` || models[1].Name != "GLM-X · Z.AI" {
		t.Fatalf("workspace models after the overlay: %v %v", models, err)
	}
	// Each app-server process owns its overlay: the reader and the catalogue.
	if pushes := f.count("account-pushes"); pushes != 2 {
		t.Fatalf("overlay pushes: %d", pushes)
	}

	// A logout in the desktop withdraws the account from the next directory read.
	f.write(filepath.Join(f.v2, "credentials.json"), `{}`)
	if err = f.p.discover(f.ctx()); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return f.count("account-pushes") == 3 })
	f.record("account-config.json", &pushed)
	for id, p := range pushed.Providers {
		if p.Access.Entitled || pushed.States[id].Current || pushed.States[id].Availability != "unavailable" {
			t.Fatalf("overlay after logout: %s %+v", id, pushed.States[id])
		}
	}
	if models, err = f.models(); err != nil || len(models) != 1 || models[0].Name != "P1" {
		t.Fatalf("workspace models after logout: %v %v", models, err)
	}

	// A plan key the user configured by hand connects that family as well.
	f.write(filepath.Join(f.v2, "provider_config.json"), `{"config":{"providerConfigRules":{"providerRules":[{"providerId":"mine","config":{"access":{"type":"zhipu-coding-plan-api-key","apiKey":"enc:v2:os:opaque"},"api":{"baseUrl":"https://api.z.ai/api/anthropic/"}}}]}}}`)
	if err = f.p.discover(f.ctx()); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return f.count("account-pushes") == 5 })
	if models, err = f.models(); err != nil || len(models) != 2 || models[1].Name != "GLM-X · Z.AI" {
		t.Fatalf("workspace models with a manual plan key: %v %v", models, err)
	}
}

// Without a provider table the overlay cannot be built. Conversations stay
// listable and personal models stay usable; only account models go missing.
func TestZCodeMissingProviderTableKeepsTheDirectory(t *testing.T) {
	f := newZCodeFixture(t)
	f.p.def.Env[zcodeBuiltinEnv] = filepath.Join(t.TempDir(), "missing.json")
	if err := f.p.Start(f.ctx()); err != nil {
		t.Fatal(err)
	}
	ctx := f.ctx()
	id := f.directory()
	if models, err := f.models(); err != nil || len(models) != 1 || models[0].Name != "P1" {
		t.Fatalf("models without a provider table: %v %v", models, err)
	}
	if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
		t.Fatal(err)
	}
	f.approve(ctx)
	f.settled(id, "completed")
	if pushes := f.count("account-pushes"); pushes != 0 {
		t.Fatalf("overlay pushed %d times without a table", pushes)
	}
}

func TestZCodeLegacyRuntimeKeepsPersonalModels(t *testing.T) {
	f := startZCodeFixture(t, "legacy-account")
	models, err := f.models()
	if err != nil || len(models) != 1 || models[0].ID != `{"providerId":"personal","modelId":"p1"}` {
		t.Fatalf("models without an account overlay: %v %v", models, err)
	}
}

func TestZCodeRuntimePreferencesFollowTheRuntime(t *testing.T) {
	// Every runtime accepts the two original keys; older ones reject the others.
	for _, tc := range []struct {
		marker   string
		rejected int
		memory   bool
	}{{"", 0, true}, {"strict-old", 1, true}, {"strict-ancient", 2, false}} {
		f := startZCodeFixture(t, tc.marker)
		if _, err := f.models(); err != nil {
			t.Fatalf("%q: %v", tc.marker, err)
		}
		var prefs map[string]any
		f.record("preferences.json", &prefs)
		_, background := prefs["agentAlwaysBackgroundEnabled"]
		_, memory := prefs["memoryEnabled"]
		if background != (tc.marker == "") || memory != tc.memory || f.count("create-rejected") != tc.rejected {
			t.Fatalf("%q: preferences %v rejected=%d", tc.marker, prefs, f.count("create-rejected"))
		}
	}
	f := startZCodeFixture(t)
	if _, err := f.models(); err != nil {
		t.Fatal(err)
	}
	var prefs map[string]any
	f.record("preferences.json", &prefs)
	// The desktop's memory gate is followed; questions are never auto-resolved
	// and sub-agents stay inside the turn that owns them.
	if prefs["memoryEnabled"] != true || prefs["agentAlwaysBackgroundEnabled"] != false || prefs["askUserQuestionAutoResolutionEnabled"] != false || prefs["nativeSearchEnhancementsEnabled"] != false {
		t.Fatalf("preferences %v", prefs)
	}
	var mcp struct {
		Ok     bool
		Reason string
	}
	f.record("mcp-auth.json", &mcp)
	if mcp.Ok || mcp.Reason != "official_auth_unavailable" {
		t.Fatalf("official MCP answer: %+v", mcp)
	}
}

func TestZCodeMissingModelFeedback(t *testing.T) {
	f := startZCodeFixture(t, "missing-model")
	ctx := f.ctx()
	id := f.directory()
	if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
		t.Fatal(err)
	}
	f.approve(ctx)
	turn := f.settled(id, "failed")
	if turn.FailureCode != "modelNotFound" || turn.Items[len(turn.Items)-1].Text != errZCodeModelMissing.Error() {
		t.Fatalf("failure without a model: %+v", turn)
	}
	// The native error text may carry request material; only the diagnosis shows.
	for _, item := range turn.Items {
		if strings.Contains(item.Text, "private fixture") {
			t.Fatal("native error text reached the conversation")
		}
	}
}

func TestZCodeCLIStartupDiagnostic(t *testing.T) {
	var diagnostic zcodeStderr
	_, _ = diagnostic.Write([]byte(strings.Repeat("x", 1<<20) + "\nError: Select a model before "))
	_, _ = diagnostic.Write([]byte("sending a message (traceId: fixture)\n"))
	if len(diagnostic) > 4096 || diagnostic.failure() != errZCodeModelMissing {
		t.Fatal("did not identify model selection failure before the event stream")
	}
	diagnostic = nil
	_, _ = diagnostic.Write([]byte("Error: fixture private data\n"))
	if diagnostic.failure() != errZCodeTurnFailed {
		t.Fatal("unrecognized private diagnostics must stay inside the adapter")
	}
}

func TestZCodeImportedFailedTurnWithoutReplyText(t *testing.T) {
	f := startZCodeFixture(t, "failed-history")
	h, err := f.p.Transcript(f.ctx(), f.directory(), "")
	if err != nil || len(h.Turns) != 1 {
		t.Fatalf("history: %v, turns=%d", err, len(h.Turns))
	}
	turn := h.Turns[0]
	if turn.Status != "failed" || turn.FailureCode != "agentLoginExpired" || len(turn.Items) != 1 || turn.Items[0].Role != "user" {
		t.Fatal("failed assistant turn did not keep its safe outcome")
	}
}

func TestZCodeExternalHistoryAndOwnedPrompt(t *testing.T) {
	f := startZCodeFixture(t)
	ctx := f.ctx()
	id := f.directory()
	h, err := f.p.Transcript(ctx, id, "")
	if err != nil || len(h.Turns) != 1 || h.Turns[0].ID != "first" || len(h.Turns[0].Items) != 1 || h.Turns[0].Items[0].Text != "displayed" {
		t.Fatalf("history %#v %v", h, err)
	}
	// Reasoning and synthetic messages stay inside the native conversation.
	for _, turn := range h.Turns {
		for _, item := range turn.Items {
			if strings.Contains(item.Text, "private") {
				t.Fatal("native history leaked a hidden message")
			}
		}
	}
	if models, err := f.p.SessionModels(ctx, id); err != nil || len(models) != 2 {
		t.Fatalf("session models: %v %v", models, err)
	}
	owned, err := f.p.Create(ctx, provider.CreateOptions{CWD: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		turn int // native turns before the prompt
	}{{id, 1}, {owned.ID, 0}} {
		epoch, _ := f.p.log.Position()
		if err = f.p.Send(ctx, tc.id, "fixture prompt"); err != nil {
			t.Fatal(err)
		}
		eventually(t, func() bool { return len(f.p.Approvals()) == 1 })
		approval := f.p.Approvals()[0]
		if approval.Method != "Edit" || approval.SessionID != tc.id || approval.TurnID == "" {
			t.Fatalf("permission approval %+v", approval)
		}
		// "Accept" is the one-time outcome; the lasting grant is not offered.
		if err = f.p.Decide(ctx, approval.ID, provider.Decision{Decision: "allow_once"}); err != nil {
			t.Fatal(err)
		}
		// The finished turn is read back from the native conversation, where
		// its messages keep their native IDs.
		eventually(t, func() bool {
			turns := f.turn(tc.id)
			return len(turns) == tc.turn+1 && turns[tc.turn].ID == "u" && turns[tc.turn].Status == "completed" && len(turns[tc.turn].Items) == 2 && turns[tc.turn].Items[0].Text == "fixture prompt" && turns[tc.turn].Items[1].Text == "你好"
		})
		// While it ran, the turn showed the tool lifecycle and streamed text.
		batch, err := f.p.Probe(ctx, tc.id, epoch, 0)
		if err != nil {
			t.Fatal(err)
		}
		var tool *provider.Item
		var reply strings.Builder
		for _, e := range batch.Events {
			switch {
			case e.Kind == "item" && e.ItemID == "call_nested":
				t.Fatal("a nested sub-agent's call surfaced as its own item")
			case e.Kind == "item" && e.ItemID == "call_1":
				tool = e.Item
			case e.Kind == "text":
				reply.WriteString(e.Delta)
			}
		}
		if tool == nil || tool.Text != "Bash: ls -la" || tool.Status != "completed" || len(tool.Activities) != 1 || tool.Activities[0].Kind != "command" || reply.String() != "你好" {
			t.Fatalf("live turn: tool %+v reply %q", tool, reply.String())
		}
	}
	if allowed := f.count("allowed"); allowed != 2 {
		t.Fatalf("one-time permissions answered: %d", allowed)
	}
	var sent string
	f.record("send-content", &sent)
	if sent != "fixture prompt" {
		t.Fatalf("prompt arrived as %q", sent)
	}
}

func TestZCodeQuestionsReachTheController(t *testing.T) {
	// Each case answers the single question differently and checks what the
	// runtime receives.
	for _, tc := range []struct {
		marker, answer, want string
		skip                 bool
	}{
		{marker: "question", answer: "A", want: `{"action":"accept","content":{"answers":{"Which?":"A"}}}`},
		{marker: "question", answer: "free text", want: `{"action":"accept","content":{"answers":{"Which?":"free text"}}}`},
		{marker: "question", want: `{"action":"accept","content":{"answers":{}}}`, skip: true},
		{marker: "plan", answer: "Approve", want: `{"action":"accept","content":{"answer_0":"approve"}}`},
		{marker: "plan", answer: "add tests first", want: `{"action":"accept","content":{"answer_0":"add tests first"}}`},
	} {
		f := startZCodeFixture(t, tc.marker)
		ctx := f.ctx()
		id := f.directory()
		if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
			t.Fatal(err)
		}
		eventually(t, func() bool { return len(f.p.Approvals()) == 1 })
		approval := f.p.Approvals()[0]
		question := tc.marker == "question"
		method, record := "ExitPlanMode", "plan.json"
		if question {
			method, record = "AskUserQuestion", "user-input.json"
		}
		if len(approval.Questions) != 1 || approval.AllowSkip != question || approval.Questions[0].ID != "q0" || approval.Method != method || len(approval.Questions[0].Options) != map[bool]int{true: 2, false: 1}[question] {
			t.Fatalf("%s: approval %+v", tc.marker, approval)
		}
		decision := provider.Decision{Decision: "skip"}
		if !tc.skip {
			decision = provider.Decision{Decision: "input"}
			decision.Answers = map[string]struct {
				Answers []string `json:"answers"`
			}{"q0": {Answers: []string{tc.answer}}}
		}
		if err := f.p.Decide(ctx, approval.ID, decision); err != nil {
			t.Fatal(err)
		}
		var answered json.RawMessage
		f.record(record, &answered)
		if string(answered) != tc.want {
			t.Fatalf("%s %q: answered %s", tc.marker, tc.answer, answered)
		}
		f.settled(id, "completed")
	}
}

func TestZCodeSendOutcomeIsNeverGuessed(t *testing.T) {
	for _, tc := range []struct{ marker, code string }{
		{"drop-send", "sendUnconfirmed"},         // no acknowledgement: not submitted twice
		{"missing-accepted", "sendUnconfirmed"},  // response did not confirm acceptance or refusal
		{"refuse-busy", "sessionBusy"},           // refused by the runtime: nothing ran
		{"drop-after-send", "replyDisconnected"}, // accepted, then the executor died
	} {
		f := startZCodeFixture(t, tc.marker)
		ctx := f.ctx()
		id := f.directory()
		if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
			t.Fatal(err)
		}
		if tc.marker == "drop-after-send" {
			f.approve(ctx) // the disconnect comes after the turn started
		}
		turn := f.settled(id, "failed")
		if turn.FailureCode != tc.code {
			t.Fatalf("%s: failure %+v", tc.marker, turn)
		}
		prompts, reply := 0, ""
		for _, item := range turn.Items {
			if item.Role == "user" && item.Text == "fixture prompt" {
				prompts++
			}
			if item.Role == "assistant" {
				reply += item.Text
			}
		}
		if prompts != 1 {
			t.Fatalf("%s: prompt recorded %d times", tc.marker, prompts)
		}
		if sends := f.count("send-count"); sends != 1 {
			t.Fatalf("%s: session/send issued %d times", tc.marker, sends)
		}
		if tc.marker == "drop-after-send" && reply != "你好" {
			t.Fatalf("reply that arrived before the disconnect was lost: %q", reply)
		}
		if tc.marker != "drop-after-send" && reply != "" {
			t.Fatalf("%s: a refused or unconfirmed prompt produced a reply", tc.marker)
		}
	}
}

func TestZCodeStopIsRepeatedUntilTheTurnEnds(t *testing.T) {
	f := startZCodeFixture(t, "stops")
	ctx := f.ctx()
	id := f.directory()
	if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool { return len(f.p.Approvals()) == 1 })
	if err := f.p.Decide(ctx, f.p.Approvals()[0].ID, provider.Decision{Decision: "allow_once"}); err != nil {
		t.Fatal(err)
	}
	if err := f.p.Interrupt(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	// The fixture ends the turn only after three stops reached it.
	f.settled(id, "interrupted")
	if stops := f.count("stop-count"); stops != 3 {
		t.Fatalf("stops delivered: %d", stops)
	}
}

func TestZCodeReadOnlyProbeAndSendRecovery(t *testing.T) {
	f := startZCodeFixture(t, "busy")
	ctx := f.ctx()
	page, err := f.p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].WriteAccess != provider.WriteReadOnly {
		t.Fatalf("locked directory: %v %v", page, err)
	}
	id := page.Sessions[0].ID
	batch, err := f.p.Probe(ctx, id, "", 0)
	if err != nil || batch.WriteAccess != provider.WriteReadOnly {
		t.Fatalf("locked probe: %v %v", batch, err)
	}
	if models, e := f.p.SessionModels(ctx, id); e != nil || len(models) != 0 {
		t.Fatalf("locked model catalogue: %v %v", models, e)
	}
	if e := f.p.ConfigureComposer(ctx, id, provider.ComposerChange{Control: "model", Value: "locked"}); !errors.Is(e, provider.ErrSessionReadOnly) {
		t.Fatalf("locked model change: %v", e)
	}
	if err = f.p.Send(ctx, id, "should stay unsent"); !errors.Is(err, provider.ErrSessionReadOnly) {
		t.Fatalf("send returned %v", err)
	}
	h, err := f.p.Transcript(ctx, id, "")
	if err != nil || len(h.Turns) != 1 || h.Turns[0].Items[0].Text != "displayed" {
		t.Fatalf("locked history: %v %v", h, err)
	}
	if len(f.p.Approvals()) != 0 || f.count("send-count") != 0 {
		t.Fatal("probing submitted a prompt")
	}
	f.unmark("busy")
	batch, err = f.p.Probe(ctx, id, "", 0)
	if err != nil || batch.WriteAccess != provider.WriteAllowed {
		t.Fatalf("released probe: %v %v", batch, err)
	}
	page, err = f.p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].WriteAccess != provider.WriteAllowed {
		t.Fatalf("stale directory after probe: %v %v", page, err)
	}
}

// A conversation that turns read-only between the send guard and the resume is
// left untouched: activation itself is the side effect read-only forbids.
func TestZCodeReadOnlyConversationIsNeverResumed(t *testing.T) {
	f := startZCodeFixture(t, "busy-late")
	err := f.p.Send(f.ctx(), f.directory(), "should stay unsent")
	if !errors.Is(err, provider.ErrSessionReadOnly) || f.count("send-count") != 0 || f.count("lookups") != 2 {
		t.Fatalf("send on a conversation that turned read-only: %v sends=%d lookups=%d", err, f.count("send-count"), f.count("lookups"))
	}
}

func TestZCodeResumeDetectsChangedStatus(t *testing.T) {
	f := startZCodeFixture(t, "busy-on-resume")
	id := f.directory()
	if err := f.p.Send(f.ctx(), id, "fixture"); !errors.Is(err, provider.ErrSessionReadOnly) || f.count("send-count") != 0 {
		t.Fatalf("busy resume accepted a send: %v", err)
	}
}

func TestZCodeRuntimeCancellationBeforeDisconnect(t *testing.T) {
	f := startZCodeFixture(t, "runtime-cancelled")
	id := f.directory()
	if err := f.p.Send(f.ctx(), id, "fixture"); err != nil {
		t.Fatal(err)
	}
	f.approve(f.ctx())
	f.settled(id, "interrupted")
	if n := f.count("send-count"); n != 1 {
		t.Fatalf("submitted %d times", n)
	}
}

func TestZCodeSelectionWithPartialReply(t *testing.T) {
	f := startZCodeFixture(t)
	id := f.directory()
	ctx := f.ctx()
	change := provider.ComposerChange{Control: "model", Value: (zcodeModelRef{"account:zai-individual-coding-plan", "GLM-OLD"}).id()}
	if err := f.p.ConfigureComposer(ctx, id, change); !errors.Is(err, errZCodeModelMissing) {
		t.Fatalf("retired model accepted: %v", err)
	}
	change.Value = (zcodeModelRef{"account:zai-individual-coding-plan", "GLM-X"}).id()
	if err := f.p.ConfigureComposer(ctx, id, change); err != nil {
		t.Fatal(err)
	}
	models, err := f.p.SessionModels(ctx, id)
	if err != nil || len(models) != 2 || !models[1].Default || models[1].ID != change.Value {
		t.Fatalf("model list after selection: %v %v", models, err)
	}
}

func TestZCodeAccessDecision(t *testing.T) {
	for _, tc := range []struct {
		kind, status string
		want         provider.WriteAccess
	}{
		{"interactive", "idle", provider.WriteAllowed},
		{"interactive", "completed", provider.WriteAllowed},
		{"interactive", "error", provider.WriteAllowed},
		{"fork", "idle", provider.WriteAllowed},
		{"interactive", "running", provider.WriteReadOnly},
		{"interactive", "waiting", provider.WriteReadOnly},
		{"interactive", "paused", provider.WriteReadOnly},
		{"interactive", "", provider.WriteReadOnly},
		{"interactive", "resuming", provider.WriteReadOnly},
		{"subagent_child", "idle", provider.WriteReadOnly},
		{"workflow_child", "idle", provider.WriteReadOnly},
		{"selection_side_chat", "idle", provider.WriteReadOnly},
		{"", "idle", provider.WriteReadOnly},
	} {
		if got := (zcodeSummary{SessionKind: tc.kind, Status: tc.status}).writeAccess(); got != tc.want {
			t.Fatalf("%s/%s: %s", tc.kind, tc.status, got)
		}
	}
}

func TestZCodeToolTitles(t *testing.T) {
	for _, tc := range []struct{ tool, input, want string }{
		{"Bash", `{"command":"ls -la"}`, "Bash: ls -la"},
		{"Bash", `{"path":"x"}`, "Bash"},
		{"Bash", `{"command":"  git   status\n--short  "}`, "Bash: git status --short"},
		{"Bash", `{"command":"` + strings.Repeat("y", 300) + `"}`, "Bash: " + strings.Repeat("y", 120) + "…"},
		{"Read", `{"file_path":"/a/b.txt"}`, "Read: /a/b.txt"},
		{"Edit", `{"file_path":" ","path":"y"}`, "Edit: y"},
		{"Grep", `{"pattern":"a\n b","path":"/x"}`, "Grep: a b"},
		{"WebFetch", `{"url":"https://example.invalid"}`, "WebFetch: https://example.invalid"},
		{"Agent", `{"description":"explore","prompt":"private"}`, "Agent: explore"},
		{"Skill", `{"skill":"review","prompt":"private"}`, "Skill: review"},
		{"Bash", `not json`, "Bash"},
	} {
		if got := zcodeToolTitle(tc.tool, json.RawMessage(tc.input)); got != tc.want {
			t.Fatalf("%s %s: %q", tc.tool, tc.input, got)
		}
	}
	for tool, want := range map[string]string{"Read": "read", "Glob": "list", "Grep": "search", "Bash": "command", "Write": "edit", "ApplyPatch": "edit", "WebSearch": "web", "Task": "agent", "TodoWrite": "tool"} {
		if got := zcodeToolKind(tool); got != want {
			t.Fatalf("%s: %s", tool, got)
		}
	}
}

// The bundled CLI answers account requests with its own login. Once a host
// answers them, every model stays on the ZCode Protocol.
func TestZCodeStandaloneFallsBackOnlyWithoutAHost(t *testing.T) {
	if zcodeBundledCLI(config.Agent{Command: "zcode", Args: []string{"app-server"}}) {
		t.Fatal("a PATH-installed CLI is not the bundled one")
	}
	bundled := config.Agent{Command: "/Applications/ZCode.app/Contents/MacOS/ZCode", Args: []string{"/Applications/ZCode.app/Contents/Resources/glm/zcode.cjs", "app-server"}, Env: map[string]string{"ELECTRON_RUN_AS_NODE": "1"}}
	if !zcodeBundledCLI(bundled) {
		t.Fatal("the desktop package was not recognized")
	}
	r := &zcodeRuntime{host: &Provider{def: bundled}}
	for providerID, want := range map[string]bool{"": true, "account:zai-individual-coding-plan": true, "personal": false} {
		if r.useStandalone(providerID) != want {
			t.Fatalf("without a host %q: standalone=%v", providerID, r.useStandalone(providerID))
		}
	}
	r.host.zcodeAuth = fakeAccountAuth{}
	if r.useStandalone("") || r.useStandalone("account:zai-individual-coding-plan") {
		t.Fatal("account models left the ZCode Protocol although a host answers")
	}
}

func TestZCodeEntitledPlans(t *testing.T) {
	for _, tc := range []struct {
		mode, plan string
		connected  bool
		want       bool
	}{
		{"individual-coding-plan", "individual-coding-plan", true, true},
		{"team-coding-plan", "team-coding-plan", true, true},
		{"individual-coding-plan", "team-coding-plan", true, false},
		{"off-peak", "individual-coding-plan", true, true},
		{"highspeed", "team-coding-plan", true, true},
		{"start-plan", "individual-coding-plan", true, false},
		{"individual-coding-plan", "", true, false},
		{"individual-coding-plan", "individual-coding-plan", false, false},
	} {
		if got := zcodeEntitled(tc.mode, tc.plan, tc.connected); got != tc.want {
			t.Fatalf("%s/%s connected=%v: %v", tc.mode, tc.plan, tc.connected, got)
		}
	}
}

// fakeAccountAuth stands in for the host-side credential source.
type fakeAccountAuth struct{ fail bool }

func (a fakeAccountAuth) requestAuth(context.Context, zcodeRuntimeHeadersAsk) (zcodeRequestAuth, error) {
	if a.fail {
		return zcodeRequestAuth{}, errors.New("project_token_login_required")
	}
	return zcodeRequestAuth{APIKey: "fixture-token"}, nil
}
func (a fakeAccountAuth) cipher(_ context.Context, operation, _ string) (string, error) {
	if a.fail {
		return "", errors.New("unavailable")
	}
	return "plain-" + operation, nil
}

func TestZCodeAccountAsksFollowTheConfiguredSource(t *testing.T) {
	for _, configured := range []bool{false, true} {
		f := startZCodeFixture(t, "ask-headers", "ask-cipher")
		if configured {
			f.write(filepath.Join(f.dir, "headers-accepted"), "")
			f.p.mu.Lock()
			f.p.zcodeAuth = fakeAccountAuth{}
			f.p.mu.Unlock()
		}
		ctx := f.ctx()
		id := f.directory()
		if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
			t.Fatal(err)
		}
		var headers struct {
			HeadersApplied bool
			RequestAuth    zcodeRequestAuth
			ErrorMessage   string
		}
		f.record("runtime-headers.json", &headers)
		var cipher struct {
			RequestID string
			Result    struct {
				OK    bool
				Value string
				Error struct{ Code string }
			}
		}
		f.record("cipher.json", &cipher)
		if cipher.RequestID != "c1" {
			t.Fatalf("cipher answer went to another request: %+v", cipher)
		}
		if configured {
			if !headers.HeadersApplied || headers.RequestAuth.APIKey != "fixture-token" || !cipher.Result.OK || cipher.Result.Value != "plain-decrypt" {
				t.Fatalf("answers with a source: %+v %+v", headers, cipher)
			}
		} else if headers.HeadersApplied || headers.ErrorMessage != zcodeNoAccountAuth || cipher.Result.OK || cipher.Result.Error.Code != "CREDENTIAL_SECURE_STORAGE_UNAVAILABLE" {
			t.Fatalf("answers without a source: %+v %+v", headers, cipher)
		}
		if !configured {
			// A declined ask fails the turn before any tool asks for permission.
			// With no source at all there is no sign-in to renew, so the failure
			// stays generic rather than sending the user to log in again.
			if turn := f.settled(id, "failed"); turn.FailureCode != "" || turn.Items[len(turn.Items)-1].Text != errZCodeTurnFailed.Error() {
				t.Fatalf("turn without a credential source: %+v", turn)
			}
			continue
		}
		// With a credential the turn goes on to its permission.
		f.approve(ctx)
		f.settled(id, "completed")
	}
	// A failing source's reason is the one sentence the runtime may repeat.
	f := startZCodeFixture(t, "ask-headers")
	f.p.mu.Lock()
	f.p.zcodeAuth = fakeAccountAuth{fail: true}
	f.p.mu.Unlock()
	ctx := f.ctx()
	id := f.directory()
	if err := f.p.Send(ctx, id, "fixture prompt"); err != nil {
		t.Fatal(err)
	}
	var headers struct {
		HeadersApplied bool
		ErrorMessage   string
	}
	f.record("runtime-headers.json", &headers)
	if headers.HeadersApplied || headers.ErrorMessage != "project_token_login_required" {
		t.Fatalf("failing source answer: %+v", headers)
	}
	if turn := f.settled(id, "failed"); turn.FailureCode != "unauthorized" {
		t.Fatalf("turn behind a failing source: %+v", turn)
	}
}

// TestZCodeInstalledRuntime reads the installed ZCode through the preset the
// app composes. It only lists and reads: nothing is sent, resumed or persisted,
// and it reports counts instead of conversation content.
func TestZCodeInstalledRuntime(t *testing.T) {
	if os.Getenv("REIGN_ZCODE_SMOKE") == "" {
		t.Skip("set REIGN_ZCODE_SMOKE=1 to read the installed ZCode runtime")
	}
	p := New(context.Background(), "zcode-smoke", zcodePreset(), t.TempDir(), nil)
	t.Cleanup(func() { _ = p.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := p.Sessions(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	writable, openable := 0, ""
	for _, s := range page.Sessions {
		if s.ID == "" || s.WriteAccess != provider.WriteAllowed && s.WriteAccess != provider.WriteReadOnly {
			t.Fatalf("directory row with access %q", s.WriteAccess)
		}
		if s.WriteAccess == provider.WriteAllowed {
			writable++
			openable = s.ID
		}
	}
	models, err := p.ProjectModels(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	account := countAccountModels(models)
	if len(models) == 0 || account == 0 {
		t.Fatalf("the installed runtime listed %d models, %d of them account models", len(models), account)
	}
	turns, items := 0, 0
	if openable != "" {
		session, err := p.SessionModels(ctx, openable)
		if err != nil {
			t.Fatal(err)
		}
		if len(session) == 0 || countAccountModels(session) == 0 {
			t.Fatalf("an original conversation lists %d models, %d of them account models", len(session), countAccountModels(session))
		}
		h, err := p.Transcript(ctx, openable, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, turn := range h.Turns {
			if turn.ID == "" {
				t.Fatal("a native turn lost its ID")
			}
			turns++
			for _, item := range turn.Items {
				if item.Role != "user" && item.Role != "assistant" || strings.TrimSpace(item.Text) == "" {
					t.Fatalf("history item with role %q", item.Role)
				}
				items++
			}
		}
	}
	t.Logf("listed %d conversations (%d writable), %d catalogue models (%d account), read %d turns and %d messages",
		len(page.Sessions), writable, len(models), account, turns, items)
}

func countAccountModels(models []provider.Model) int {
	n := 0
	for _, m := range models {
		if strings.HasPrefix(m.ID, `{"providerId":"account:`) {
			n++
		}
	}
	return n
}
