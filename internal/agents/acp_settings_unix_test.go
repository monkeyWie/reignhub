//go:build unix

package agents

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
)

// TestAgyACPBridgeFixture acts as a real ACP subprocess simulating Antigravity:
// session/load resets configOptions to defaults (high / default), and
// --dangerously-skip-permissions enables full-access mode at process launch.
func TestAgyACPBridgeFixture(t *testing.T) {
	if os.Getenv("REIGN_AGY_BRIDGE_FIXTURE") != "1" {
		return
	}
	fullFlag := slices.Contains(os.Args, "--dangerously-skip-permissions")
	omitModeOnFull := os.Getenv("REIGN_AGY_OMIT_MODE_ON_FULL") == "1" && fullFlag
	legacyModes := os.Getenv("REIGN_AGY_LEGACY_MODES") == "1"
	var mu sync.Mutex
	write := func(v any) {
		data, _ := json.Marshal(v)
		data = append(data, '\n')
		mu.Lock()
		defer mu.Unlock()
		_, _ = os.Stdout.Write(data)
	}
	notify := func(session, kind string, extra map[string]any) {
		u := map[string]any{"sessionUpdate": kind}
		for k, v := range extra {
			u[k] = v
		}
		write(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": session, "update": u}})
	}
	defaultOptions := func() []map[string]any {
		opts := []map[string]any{
			{
				"type": "select", "id": "model", "category": "model", "name": "Model", "currentValue": "gemini-4-neon",
				"options": []map[string]string{
					{"value": "gemini-4-neon", "name": "Gemini Neon"},
					{"value": "gemini-4-pro", "name": "Gemini Pro"},
				},
			},
			{
				"type": "select", "id": "thought_level", "category": "thought_level", "name": "Thinking Level", "currentValue": "high",
				"options": []map[string]string{
					{"value": "low", "name": "Low"},
					{"value": "medium", "name": "Medium"},
					{"value": "high", "name": "High"},
					{"value": "xhigh", "name": "Extra High"},
				},
			},
		}
		if !omitModeOnFull && !legacyModes {
			opts = append(opts, map[string]any{
				"type": "select", "id": "mode", "category": "mode", "name": "Mode", "currentValue": "default",
				"options": []map[string]string{
					{"value": "default", "name": "Default", "description": "Ask before edits"},
					{"value": "accept-edits", "name": "Accept Edits", "description": "Auto accept edits"},
					{"value": "auto", "name": "Auto", "description": "Auto review"},
					{"value": "plan", "name": "Plan", "description": "Plan only"},
				},
			})
		}
		return opts
	}
	defaultModes := func() map[string]any {
		if !legacyModes || omitModeOnFull {
			return nil
		}
		return map[string]any{
			"currentModeId": "default",
			"availableModes": []map[string]string{
				{"id": "default", "name": "Default", "description": "Ask before edits"},
				{"id": "accept-edits", "name": "Accept Edits", "description": "Auto accept edits"},
				{"id": "auto", "name": "Auto", "description": "Auto review"},
				{"id": "plan", "name": "Plan", "description": "Plan only"},
			},
		}
	}
	options := defaultOptions()
	modes := defaultModes()
	var lastPrompt string
	reader := bufio.NewScanner(os.Stdin)
	reader.Buffer(make([]byte, 65536), 32<<20)
	for reader.Scan() {
		var msg map[string]json.RawMessage
		if json.Unmarshal(reader.Bytes(), &msg) != nil {
			continue
		}
		var method string
		_ = json.Unmarshal(msg["method"], &method)
		var params map[string]json.RawMessage
		_ = json.Unmarshal(msg["params"], &params)
		reply := func(result any) {
			write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg["id"]), "result": result})
		}
		switch method {
		case "initialize":
			reply(map[string]any{
				"protocolVersion": 1,
				"agentCapabilities": map[string]any{
					"loadSession":         true,
					"promptCapabilities":  map[string]bool{"image": false, "embeddedContext": true},
					"sessionCapabilities": map[string]any{},
				},
				"agentInfo":   map[string]string{"name": "AgyFixture", "version": "1.6.2"},
				"authMethods": []any{},
			})
		case "session/new":
			options = defaultOptions()
			modes = defaultModes()
			res := map[string]any{"sessionId": "agy-session-1", "configOptions": options}
			if modes != nil {
				res["modes"] = modes
			}
			reply(res)
		case "session/load":
			var native string
			_ = json.Unmarshal(params["sessionId"], &native)
			// Simulate agy acp resetting thought_level & mode back to defaults on load.
			options = defaultOptions()
			modes = defaultModes()
			if stateFile := os.Getenv("REIGN_AGY_REPLAY_FILE"); stateFile != "" {
				if raw, err := os.ReadFile(stateFile); err == nil && len(raw) > 0 {
					var pairs []struct{ User, Assistant string }
					if json.Unmarshal(raw, &pairs) == nil && len(pairs) > 0 {
						for _, pair := range pairs {
							if pair.User != "" {
								notify(native, "user_message_chunk", map[string]any{"content": map[string]string{"type": "text", "text": pair.User}})
							}
							if pair.Assistant != "" {
								notify(native, "agent_message_chunk", map[string]any{"content": map[string]string{"type": "text", "text": pair.Assistant}})
							}
						}
					}
				}
			}
			res := map[string]any{"configOptions": options}
			if modes != nil {
				res["modes"] = modes
			}
			reply(res)
		case "session/set_mode":
			var modeID string
			_ = json.Unmarshal(params["modeId"], &modeID)
			if modes == nil {
				write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg["id"]), "error": map[string]any{"code": -32602, "message": "modes unavailable"}})
				continue
			}
			modes["currentModeId"] = modeID
			reply(map[string]any{})
		case "session/set_config_option":
			var id, value string
			_ = json.Unmarshal(params["configId"], &id)
			_ = json.Unmarshal(params["value"], &value)
			updated := false
			for i := range options {
				if options[i]["id"] == id {
					options[i]["currentValue"] = value
					updated = true
					break
				}
			}
			if !updated {
				write(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg["id"]), "error": map[string]any{"code": -32602, "message": "unknown option"}})
				continue
			}
			reply(map[string]any{"configOptions": options})
		case "session/prompt":
			var native string
			_ = json.Unmarshal(params["sessionId"], &native)
			var blocks []struct{ Text string }
			_ = json.Unmarshal(params["prompt"], &blocks)
			if len(blocks) > 0 {
				lastPrompt = blocks[0].Text
			}
			appendPair := func(user, assistant string) {
				if stateFile := os.Getenv("REIGN_AGY_REPLAY_FILE"); stateFile != "" {
					var pairs []map[string]string
					if raw, err := os.ReadFile(stateFile); err == nil && len(raw) > 0 {
						_ = json.Unmarshal(raw, &pairs)
					}
					pairs = append(pairs, map[string]string{"User": user, "Assistant": assistant})
					raw, _ := json.Marshal(pairs)
					_ = os.WriteFile(stateFile, raw, 0600)
				}
			}
			if lastPrompt == "hang-until-close" {
				appendPair(lastPrompt, "")
				notify(native, "tool_call", map[string]any{"toolCallId": "tool-hang", "title": "Restart app", "kind": "execute", "status": "in_progress"})
				for reader.Scan() {
				}
				return
			}
			answer := "completed with full=" + map[bool]string{true: "on", false: "off"}[fullFlag]
			appendPair(lastPrompt, answer)
			notify(native, "tool_call", map[string]any{"toolCallId": "tool-1", "title": "Inspect files", "kind": "read", "status": "completed"})
			time.Sleep(15 * time.Millisecond)
			notify(native, "agent_message_chunk", map[string]any{"content": map[string]string{"type": "text", "text": answer}})
			reply(map[string]string{"stopReason": "end_turn"})
		}
	}
	os.Exit(0)
}

func agyBridgeProvider(t *testing.T, dir string, omitModeOnFull, legacyModes bool) (*Provider, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(dir, "agy-calls.log")
	replayFile := filepath.Join(dir, "replay.json")
	def := Catalog(nil)["antigravity"]
	def.Command = filepath.Join(dir, "agy")
	def.Env = map[string]string{
		"HOME":                     dir,
		"PATH":                     "/bin:/usr/bin",
		"TEST_EXE":                 exe,
		"ARGS_LOG":                 argsLog,
		"REIGN_AGY_BRIDGE_FIXTURE": "1",
		"REIGN_AGY_REPLAY_FILE":    replayFile,
	}
	if omitModeOnFull {
		def.Env["REIGN_AGY_OMIT_MODE_ON_FULL"] = "1"
	}
	if legacyModes {
		def.Env["REIGN_AGY_LEGACY_MODES"] = "1"
	}
	script := `#!/bin/sh
echo "$*" >> "$ARGS_LOG"
case "$*" in
  "acp --help")
    printf 'Checking for updates\n'
    printf >&2 'Start the ACP server\n\nFlags:\n  --dangerously-skip-permissions    Auto-approve all tool permission requests\n'
    ;;
  acp|acp\ *)
    exec "$TEST_EXE" -test.run=TestAgyACPBridgeFixture -- "$@"
    ;;
  *)
    exit 97
    ;;
esac
`
	if err = os.WriteFile(def.Command, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	p := New(context.Background(), "antigravity", def, dir, nil)
	t.Cleanup(func() { _ = p.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return p, argsLog
}

func TestAgyACPSettingsRestoreAndFullAccessBridge(t *testing.T) {
	cases := []struct {
		name           string
		omitModeOnFull bool
		legacyModes    bool
	}{
		{name: "keeps-mode"},
		{name: "omits-mode-on-full", omitModeOnFull: true},
		{name: "legacy-modes", legacyModes: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			workspace := t.TempDir()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			p, argsLog := agyBridgeProvider(t, dir, tc.omitModeOnFull, tc.legacyModes)
			draft, err := p.ProjectPermissions(ctx, workspace)
			if err != nil || len(draft) != 1 || draft[0].Selected != "" || len(p.sessions) != 0 {
				t.Fatalf("draft permissions: %+v %v", draft, err)
			}
			if c, ok := findComposerChoice(&draft[0], acpFullAccessChoiceID); !ok || !c.FullAccess {
				t.Fatal("missing full access confirmation in draft")
			}
			s, err := p.Create(ctx, provider.CreateOptions{CWD: workspace, Model: "gemini-4-pro"})
			if err != nil {
				t.Fatal(err)
			}
			// Verify canonical intermediate mapping on effort and permission choices.
			controls, err := p.ComposerControls(ctx, s.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			effortCtrl := findComposerControl(controls, "effort", "effort")
			permCtrl := findComposerControl(controls, "", "permission")
			if effortCtrl == nil || permCtrl == nil {
				t.Fatalf("missing effort or permission controls: %+v", controls)
			}
			xhighChoice, ok := findComposerChoice(effortCtrl, "xhigh")
			if !ok || xhighChoice.EffortLevel != provider.EffortXHigh {
				t.Fatalf("xhigh not normalized: %+v", effortCtrl)
			}
			planChoice, ok := findComposerChoice(permCtrl, "plan")
			if !ok || planChoice.PermissionMode != provider.PermissionPlan {
				t.Fatalf("plan choice not mapped to PermissionPlan: %+v", permCtrl)
			}
			fullChoice, ok := findComposerChoice(permCtrl, acpFullAccessChoiceID)
			if !ok || fullChoice.PermissionMode != provider.PermissionFull || !fullChoice.FullAccess {
				t.Fatalf("bridged full-access choice missing: %+v", permCtrl)
			}

			// Set effort to xhigh using canonical intermediate value, and switch to Full Access.
			if err := p.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "effort", Value: "xhigh", Model: "gemini-4-pro"}); err != nil {
				t.Fatal(err)
			}
			if err := p.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "permission", Value: "full"}); err != nil {
				t.Fatal(err)
			}
			controls, err = p.ComposerControls(ctx, s.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			modelCtrl := findComposerControl(controls, "model", "")
			effortCtrl = findComposerControl(controls, "effort", "effort")
			permCtrl = findComposerControl(controls, "", "permission")
			if modelCtrl == nil || modelCtrl.Selected != "gemini-4-pro" ||
				effortCtrl == nil || effortCtrl.Selected != "xhigh" || effortCtrl.SelectedEffort != provider.EffortXHigh ||
				permCtrl == nil || permCtrl.SelectedPermission != provider.PermissionFull {
				t.Fatalf("settings lost after full-access respawn: %+v", controls)
			}

			// Execute a real turn and verify full-access flag, assistant timestamp, and turn duration.
			epoch, after := p.log.Position()
			if err := p.SendWithModel(ctx, s.ID, "verify full access", "gemini-4-pro"); err != nil {
				t.Fatal(err)
			}
			eventually(t, func() bool {
				tr, err := p.Transcript(ctx, s.ID, "")
				return err == nil && tr.Session.Status == "completed"
			})
			tr, err := p.Transcript(ctx, s.ID, "")
			if err != nil || len(tr.Turns) != 1 {
				t.Fatalf("transcript=%+v err=%v", tr, err)
			}
			turn := tr.Turns[0]
			if turn.DurationMS == nil || *turn.DurationMS <= 0 {
				t.Fatalf("missing turn duration: %+v", turn)
			}
			reply, ok := lastAssistantMessage(turn.Items)
			if !ok || reply.Text != "completed with full=on" || reply.TimestampMS == nil || *reply.TimestampMS <= 0 {
				t.Fatalf("missing reply timestamp or full-access execution: %+v", turn.Items)
			}
			batch, err := p.Probe(ctx, s.ID, epoch, after)
			if err != nil {
				t.Fatal(err)
			}
			sawTurnDuration := false
			for _, ev := range batch.Events {
				if ev.Kind == "turn" && ev.Status == "completed" && ev.DurationMS != nil && *ev.DurationMS == *turn.DurationMS {
					sawTurnDuration = true
				}
			}
			if !sawTurnDuration {
				t.Fatalf("completed turn event omitted durationMs: %+v", batch.Events)
			}

			// Restart ReignHub: agy session/load resets thought_level/mode to defaults and
			// replays text without timestamps/tools. Verify ReignHub restores everything.
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			restarted, _ := agyBridgeProvider(t, dir, tc.omitModeOnFull, tc.legacyModes)
			restoredControls, err := restarted.ComposerControls(ctx, s.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			rm := findComposerControl(restoredControls, "model", "")
			re := findComposerControl(restoredControls, "effort", "effort")
			rp := findComposerControl(restoredControls, "", "permission")
			if rm == nil || rm.Selected != "gemini-4-pro" ||
				re == nil || re.Selected != "xhigh" || re.SelectedEffort != provider.EffortXHigh ||
				rp == nil || rp.SelectedPermission != provider.PermissionFull {
				t.Fatalf("restarted session lost model/effort/full-access: %+v", restoredControls)
			}
			restartedTr, err := restarted.Transcript(ctx, s.ID, "")
			if err != nil || len(restartedTr.Turns) != 1 {
				t.Fatalf("restarted transcript=%+v err=%v", restartedTr, err)
			}
			rt0 := restartedTr.Turns[0]
			if rt0.DurationMS == nil || *rt0.DurationMS != *turn.DurationMS {
				t.Fatalf("restarted replay lost turn duration: got %v want %v", rt0.DurationMS, *turn.DurationMS)
			}
			rReply, ok := lastAssistantMessage(rt0.Items)
			if !ok || rReply.TimestampMS == nil || *rReply.TimestampMS != *reply.TimestampMS || !hasToolItems(rt0.Items) {
				t.Fatalf("restarted replay lost assistant timestamp or tools: %+v", rt0.Items)
			}

			// Switch back from full access to auto review and verify respawn without flag.
			if err := restarted.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "permission", Value: "auto"}); err != nil {
				t.Fatal(err)
			}
			afterSwitch, err := restarted.ComposerControls(ctx, s.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			am := findComposerControl(afterSwitch, "model", "")
			ae := findComposerControl(afterSwitch, "effort", "effort")
			ap := findComposerControl(afterSwitch, "", "permission")
			if am == nil || am.Selected != "gemini-4-pro" ||
				ae == nil || ae.Selected != "xhigh" ||
				ap == nil || ap.Selected != "auto" || ap.SelectedPermission != provider.PermissionAutoReview {
				t.Fatalf("leaving full-access broke settings: %+v", afterSwitch)
			}

			// Change effort on the idle completed session (s.Turns == nil), then restart
			// a second time to verify idle settings persistence and history preservation.
			if err := restarted.ConfigureComposer(ctx, s.ID, provider.ComposerChange{Control: "effort", Value: "medium", Model: "gemini-4-pro"}); err != nil {
				t.Fatal(err)
			}
			if err := restarted.Close(); err != nil {
				t.Fatal(err)
			}
			restarted2, _ := agyBridgeProvider(t, dir, tc.omitModeOnFull, tc.legacyModes)
			restored2, err := restarted2.ComposerControls(ctx, s.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			r2m := findComposerControl(restored2, "model", "")
			r2e := findComposerControl(restored2, "effort", "effort")
			r2p := findComposerControl(restored2, "", "permission")
			if r2m == nil || r2m.Selected != "gemini-4-pro" ||
				r2e == nil || r2e.Selected != "medium" || r2e.SelectedEffort != provider.EffortMedium ||
				r2p == nil || r2p.Selected != "auto" || r2p.SelectedPermission != provider.PermissionAutoReview {
				t.Fatalf("second restart lost idle settings: %+v", restored2)
			}
			tr2, err := restarted2.Transcript(ctx, s.ID, "")
			if err != nil || len(tr2.Turns) != 1 || tr2.Turns[0].DurationMS == nil || *tr2.Turns[0].DurationMS != *turn.DurationMS {
				t.Fatalf("second restart lost turn history or duration: %+v err=%v", tr2, err)
			}

			callsRaw, _ := os.ReadFile(argsLog)
			if !strings.Contains(string(callsRaw), "acp --dangerously-skip-permissions") {
				t.Fatalf("expected --dangerously-skip-permissions launch in log:\n%s", callsRaw)
			}
		})
	}
}

func TestAgyACPRestartMidTurnPreservesFailedStatusAndPriorTimestamps(t *testing.T) {
	dir := t.TempDir()
	workspace := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	p, _ := agyBridgeProvider(t, dir, false, false)
	s, err := p.Create(ctx, provider.CreateOptions{CWD: workspace, Model: "gemini-4-neon"})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SendWithModel(ctx, s.ID, "first turn", "gemini-4-neon"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		tr, err := p.Transcript(ctx, s.ID, "")
		return err == nil && tr.Session.Status == "completed" && len(tr.Turns) == 1
	})
	before, err := p.Transcript(ctx, s.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	firstReply, ok := lastAssistantMessage(before.Turns[0].Items)
	if !ok || firstReply.TimestampMS == nil || before.Turns[0].DurationMS == nil {
		t.Fatalf("first turn missing timing: %+v", before.Turns[0])
	}

	// Start a second turn that stays inProgress when ReignHub restarts.
	if err := p.SendWithModel(ctx, s.ID, "hang-until-close", "gemini-4-neon"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		tr, err := p.Transcript(ctx, s.ID, "")
		return err == nil && len(tr.Turns) == 2 && hasToolItems(tr.Turns[1].Items)
	})
	mid, err := p.Transcript(ctx, s.ID, "")
	if err != nil || mid.Turns[1].Items[0].TimestampMS == nil {
		t.Fatalf("in-progress turn missing user timestamp: %+v err=%v", mid, err)
	}
	secondUserTS := *mid.Turns[1].Items[0].TimestampMS

	// Close provider mid-turn (simulating ReignHub restart).
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopen on a fresh provider: AGY replays both turns with no timestamps and
	// appendReplay defaults to "completed". Verify Turn 0 keeps its timing and
	// Turn 1 preserves Status="failed" and user timestamp.
	restarted, _ := agyBridgeProvider(t, dir, false, false)
	if _, err := restarted.ComposerControls(ctx, s.ID, ""); err != nil {
		t.Fatal(err)
	}
	after, err := restarted.Transcript(ctx, s.ID, "")
	if err != nil || len(after.Turns) != 2 {
		t.Fatalf("after restart transcript=%+v err=%v", after, err)
	}
	if after.Session.Status != "failed" {
		t.Fatalf("expected session status failed, got %q", after.Session.Status)
	}
	t0 := after.Turns[0]
	r0, ok := lastAssistantMessage(t0.Items)
	if !ok || r0.TimestampMS == nil || *r0.TimestampMS != *firstReply.TimestampMS || t0.DurationMS == nil || *t0.DurationMS != *before.Turns[0].DurationMS {
		t.Fatalf("turn 0 lost timing after restart: %+v", t0)
	}
	t1 := after.Turns[1]
	if t1.Status != "failed" || t1.FailureCode != "hostRestarted" || t1.Items[0].TimestampMS == nil || *t1.Items[0].TimestampMS != secondUserTS || !hasToolItems(t1.Items) {
		t.Fatalf("turn 1 lost failed status, timestamp, or tool activity after restart: %+v", t1)
	}
}
