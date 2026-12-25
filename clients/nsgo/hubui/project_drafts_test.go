package hubui

import (
	"context"
	"errors"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type firstMessageFixture struct {
	*projectCreationAPI
	requests chan Object
}

const firstMetadataError = "failed to read thread: thread-store internal error: failed to read session metadata"
const unsupportedTurnList = "list_turns is not supported yet (RPC -32601)"

type firstCodexHistoryAPI struct {
	*projectCreationAPI
	ack, turn    chan struct{}
	reads, sends atomic.Int32
	missingReads int32
	historyError string
	sendError    error
}

func (f *firstCodexHistoryAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.cached" && str(r, "session") == "created" {
		return nil, nil
	}
	if method == "client.call" && str(r, "session") == "created" {
		switch str(r, "method") {
		case "send":
			f.sends.Add(1)
			select {
			case <-f.ack:
				return nil, f.sendError
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case "watch":
			if flag(r, "probe") {
				return Object{"reset": true, "epoch": "host"}, nil
			}
			select {
			case <-f.turn:
				return Object{"epoch": "host", "cursor": 1, "events": []Object{{"id": 1, "kind": "turn", "turnId": "first", "status": "inProgress"}}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case "transcript":
			if f.reads.Add(1) <= f.missingReads {
				code := provider.FirstTurnPending
				switch f.historyError {
				case unsupportedTurnList:
					code = provider.TurnListUnavailable
				case firstMetadataError:
					code = provider.MetadataPending
				}
				return nil, &provider.Failure{Code: code, Cause: errors.New(f.historyError)}
			}
			return Object{"streamEpoch": "host", "streamCursor": 1, "turns": []Object{{"id": "first", "status": "completed", "items": []Object{{"id": "prompt", "role": "user", "text": "first prompt"}}}}}, nil
		}
	}
	return f.projectCreationAPI.Call(ctx, method, p, target, r)
}

func TestNewCodexSessionFirstMessageHistory(t *testing.T) {
	for _, mode := range []string{"acknowledged", "live-before-ack", "turn-list-pending", "unsupported-then-ready", "send-rejected", "persistent-error"} {
		t.Run(mode, func(t *testing.T) {
			f := &firstCodexHistoryAPI{projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 2)}, ack: make(chan struct{}), turn: make(chan struct{}, 1), missingReads: 1}
			f.historyError = firstMetadataError
			if mode == "unsupported-then-ready" {
				f.historyError = unsupportedTurnList
				f.missingReads = 3
			}
			if mode == "send-rejected" {
				f.sendError = errors.New("Agent 尚未就绪: 正在连接")
			}
			if mode == "turn-list-pending" || mode == "send-rejected" {
				f.historyError = "thread created is not materialized yet; thread/turns/list is unavailable before first user message (RPC -32600)"
				f.missingReads = 3
			}
			if mode == "persistent-error" {
				f.missingReads = 10
			}
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.api = f
				return s.workspaceView(cx)
			}, nsgotest.Size(1024, 800), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
			app.Post(func() {
				s.selectSession(s.newProjectDraft(projectLocation{Target: "remote", Provider: "codex-app", Path: "/remote/project", NativeProjects: map[string]string{"codex-app": "native"}}, "/remote/project", "/remote/assets"))
				s.changeDraft("first prompt")
			})
			app.WaitUntil(time.Second, s.canSend)
			app.Press("id:send-message")
			app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
			creation := <-f.writes
			if str(object(creation.request["options"]), "projectId") != "native" {
				t.Fatal("first send lost selected project")
			}
			creation.result <- nil
			app.WaitUntil(time.Second, func() bool { return f.sends.Load() == 1 && s.stream != nil && s.stream.epoch == "host" })
			if f.reads.Load() != 0 {
				t.Fatal("read history before the first turn")
			}
			if mode == "live-before-ack" {
				f.turn <- struct{}{}
			} else {
				close(f.ack)
			}
			if mode == "send-rejected" {
				app.WaitUntil(time.Second, func() bool { return s.pendingSend() == "" && f.reads.Load() > 0 })
				local := s.outgoing[s.key()]
				if len(local) != 1 || local[0].Status != "failed" || app.Exists("id:transcript-placeholder") || app.Exists("text:正在等待 Codex 同步首轮消息…") {
					t.Fatal("failed first send was obscured by history feedback")
				}
			} else if mode == "persistent-error" {
				app.WaitFor("text:消息加载失败："+firstMetadataError, 4*time.Second)
				app.Find("id:retry-transcript")
				if f.reads.Load() != 3 {
					t.Fatal("unexpected history retry count", f.reads.Load())
				}
			} else {
				wantReads := int32(2)
				if mode == "unsupported-then-ready" || mode == "turn-list-pending" {
					app.WaitUntil(2*time.Second, func() bool { return f.reads.Load() >= 2 || app.Exists("id:retry-transcript") })
					app.Find("text:正在等待 Codex 同步首轮消息…")
					if app.Exists("id:retry-transcript") || app.Exists("text:消息加载失败："+f.historyError) {
						t.Fatal("temporary turn-list error exposed as a failed history load")
					}
					wantReads = 4
				}
				app.WaitUntil(5*time.Second, func() bool {
					return s.stream.verified && len(s.outgoing[s.key()]) == 0 && !app.Exists("id:transcript-placeholder")
				})
				if f.reads.Load() != wantReads || len(s.messageRows) != 1 || s.messageRows[0].Text != "first prompt" || s.stream.historyError != nil || app.Exists("id:transcript-placeholder") {
					t.Fatal("first history did not reconcile a single user message", f.reads.Load(), s.messageRows)
				}
				if mode == "live-before-ack" {
					close(f.ack)
				}
			}
			app.WaitUntil(time.Second, func() bool { return s.pendingSend() == "" })
			if f.sends.Load() != 1 || len(f.writes) != 0 {
				t.Fatal("history recovery repeated creation or submission")
			}
		})
	}
}

func TestCodexUnsupportedTurnListAfterFirstSendWindow(t *testing.T) {
	for _, mode := range []string{"established", "reopened-during-first-send-window"} {
		t.Run(mode, func(t *testing.T) {
			f := &firstCodexHistoryAPI{
				projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}},
				historyError:       unsupportedTurnList, missingReads: 100,
			}
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.api = f
				return s.workspaceView(cx)
			}, nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
			app.Post(func() {
				if mode == "reopened-during-first-send-window" {
					s.firstCodexTurns = map[string]time.Time{"remote|codex-app|created": time.Now().Add(500 * time.Millisecond)}
				}
				s.selectSession(Object{"deviceId": "remote", "providerId": "codex-app", "id": "created"})
			})
			if mode == "reopened-during-first-send-window" {
				app.WaitFor("text:正在等待 Codex 同步首轮消息…", time.Second)
			}
			app.WaitFor("text:消息加载失败："+unsupportedTurnList, 2*time.Second)
			app.Find("id:retry-transcript")
			if mode == "established" && f.reads.Load() != 1 || f.sends.Load() != 0 {
				t.Fatal("opening history retried an established turn list or submitted a message")
			}
		})
	}
}

func (f *firstMessageFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" {
		op := str(r, "method")
		if str(r, "provider") == projectDraftProvider {
			f.requests <- r
			return nil, context.Canceled
		}
		switch op {
		case "models":
			if str(r, "session") == "" && str(object(r["options"]), "cwd") == "/remote/project" {
				return []Object{{"id": "fixture-model", "name": "Fixture model", "default": true, "effort": Object{"id": "effort", "selected": "high", "choices": []Object{{"id": "low", "label": "low"}, {"id": "high", "label": "high"}}}}}, nil
			}
		case "composer.configure", "send", "attachment.begin", "attachment.write", "attachment.finish":
			record := copyObject(r)
			record["target"] = target
			f.requests <- record
			file := object(r["params"])
			switch op {
			case "attachment.begin":
				return Object{"id": str(file, "id"), "offset": 0}, nil
			case "attachment.write":
				return Object{"offset": 7}, nil
			case "attachment.finish":
				return Object{"attachment": Object{"id": str(file, "id"), "sha256": hashBytes([]byte("fixture")), "size": 7}}, nil
			}
			return nil, nil
		}
	}
	return f.projectCreationAPI.Call(ctx, method, p, target, r)
}
func TestProjectFirstMessageKeepsRouteThroughNavigation(t *testing.T) {
	f := &firstMessageFixture{&projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 2)}, make(chan Object, 16)}
	var s *State
	var previous Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		previous = s.selected
		w := s.workspaces["remote"]
		caps := object(w.providers[1]["capabilities"])
		caps["fileInput"] = true
		caps["composerSettings"] = true
		w.providers = append(w.providers, Object{"id": "disabled", "enabled": false})
		s.workspaces["remote"] = w
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 800), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "remote", Provider: "pi", Path: "/remote/project"}))
	})
	app.WaitFor("text:Fixture model 高", time.Second)
	app.Type("id:chat-input", "send only here")
	app.Press("id:model-selector")
	app.WaitFor("id:effort-thumb", time.Second)
	if app.Exists("id:project-agent-disabled") {
		t.Fatal("disabled Agent listed")
	}
	app.Screenshot("project-agent-effort-picker")
	app.Focus("id:effort-thumb")
	app.Key("home")
	app.Key("escape")
	app.Post(func() { s.addUpload("fixture.txt", "text/plain", []byte("fixture")) })
	app.WaitUntil(time.Second, func() bool { return s.canSend() })
	if len(f.requests) != 0 || len(f.writes) != 0 {
		t.Fatal("draft wrote to host before send")
	}
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) > 0 })
	create := <-f.writes
	app.Post(func() { s.selectSession(previous); s.changeDraft("keep this draft") })
	app.WaitFor("id:chat-input", time.Second)
	create.result <- nil
	app.WaitUntil(3*time.Second, func() bool { return len(f.requests) >= 5 })
	for _, method := range []string{"composer.configure", "attachment.begin", "attachment.write", "attachment.finish", "send"} {
		q := <-f.requests
		if str(q, "method") != method || str(q, "target") != "remote" || str(q, "provider") != "pi" || str(q, "session") != "created" {
			t.Fatal("wrong first-message route", q)
		}
		if method == "composer.configure" && str(object(q["params"]), "value") != "low" {
			t.Fatal("wrong explicit effort", q)
		}
		if method == "send" && (str(q, "text") != "send only here" || str(q, "model") != "fixture-model" || len(q["attachments"].([]string)) != 1) {
			t.Fatal("wrong first message", q)
		}
	}
	if !strings.Contains(s.key(), "|design") || app.Find("id:chat-input").Text != "keep this draft" || len(f.writes) != 0 || len(f.requests) != 0 {
		t.Fatal("first send disrupted navigation or repeated a write")
	}
	app.Press("id:navigate-back")
	app.WaitUntil(time.Second, func() bool { return s.key() == "remote|pi|created" })
	app.Press("id:navigate-forward")
	app.WaitUntil(time.Second, func() bool { return app.Find("id:chat-input").Text == "keep this draft" })
}

func TestUnknownProjectCreationStaysBlockedAfterReopen(t *testing.T) {
	testUnconfirmedDraft(t, 1100, core.Environment{Locale: "zh-CN", OS: core.OSMacOS, Idiom: core.IdiomDesktop})
}

func TestUnknownProjectCreationOnPhone(t *testing.T) {
	testUnconfirmedDraft(t, 360, core.Environment{Locale: "zh-CN", OS: core.OSAndroid, Idiom: core.IdiomPhone, Dark: true})
}

func testUnconfirmedDraft(t *testing.T, width core.Points, env core.Environment) {
	f := &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 3)}
	var s *State
	var previous Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setAppearance(choose(env.Dark, "dark", "light"))
		s.api = f
		previous = s.selected
		return s.workspaceView(cx)
	}, nsgotest.Size(width, 800), nsgotest.Environment(env))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "remote", Provider: "pi", Path: "/fixture/project", Title: "Workspace"}))
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil && s.canSubmitMessage() })
	app.Type("id:chat-input", "keep after disconnect")
	app.WaitUntil(time.Second, func() bool { return s.canSend() })
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
	w := <-f.writes
	if app.Exists("id:draft-creation-status") {
		t.Fatal("in-flight creation was reported as unconfirmed")
	}
	w.result <- context.DeadlineExceeded
	app.WaitFor("id:draft-creation-status", time.Second)
	app.Settle()
	status := globalBounds(app.Find("id:draft-creation-status"))
	heading := globalBounds(app.Find("id:start-heading"))
	card := globalBounds(app.Find("id:composer-card"))
	if app.Exists("id:error-banner") || status.Origin.Y < heading.Origin.Y+heading.Size.Height || status.Origin.Y+status.Size.Height > card.Origin.Y || status.Origin.X < 0 || status.Origin.X+status.Size.Width > width {
		t.Fatalf("expected only inline feedback between heading and editor: %v %v %v", heading, status, card)
	}
	app.Screenshot(choose(width < 650, "unconfirmed-draft-phone", "unconfirmed-draft-desktop"))
	row := s.selected
	app.Post(func() { s.selectSession(previous) })
	app.Settle()
	if app.Exists("id:error-banner") || app.Exists("id:draft-creation-status") {
		t.Fatal("draft feedback leaked into another conversation")
	}
	app.Post(func() {
		s.loadProjectDrafts()
		s.selectSession(row)
		s.send("send")
	})
	app.WaitFor("id:draft-creation-status", time.Second)
	app.Settle()
	d := s.projectDraft(s.selected)
	if d == nil || !d.Creating || s.canSend() || len(f.writes) != 0 || app.Exists("id:error-banner") || app.Find("id:chat-input").Text != "keep after disconnect" {
		t.Fatal("lost unknown-create fence or draft on reopen")
	}
}

func TestRejectedProjectCreationFeedbackStaysWithDraft(t *testing.T) {
	f := &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 2)}
	var s *State
	var previous, draft Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		previous = s.selected
		return s.workspaceView(cx)
	}, nsgotest.Size(1080, 800))
	app.Post(func() {
		draft = s.newProjectDraft(projectLocation{Target: "remote", Provider: "pi", Path: "/fixture/project"})
		s.selectSession(draft)
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil && s.canSubmitMessage() })
	app.Type("id:chat-input", "keep after rejection")
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
	(<-f.writes).result <- errors.New("project unavailable")
	app.WaitFor("id:error-banner", time.Second)
	if !s.errorAtComposer() || !s.canSend() || app.Exists("id:draft-creation-status") {
		t.Fatal("definitive rejection must allow manual retry at the composer")
	}
	app.Post(func() { s.selectSession(previous) })
	app.Settle()
	if app.Exists("id:error-banner") {
		t.Fatal("navigating away promoted a creation failure to a global error")
	}
	app.Post(func() { s.selectSession(draft) })
	app.WaitUntil(time.Second, func() bool { return s.canSend() })
	if app.Exists("id:error-banner") || app.Find("id:chat-input").Text != "keep after rejection" || len(f.writes) != 0 {
		t.Fatal("reopening repeated the error, discarded the draft or retried creation")
	}
}

type agyFirstPermissionAPI struct {
	*projectCreationAPI
	configureStarted chan struct{}
	configureRelease chan error
	configured       atomic.Bool
	settingsReads    atomic.Int32
	sends            atomic.Int32
}

func (f *agyFirstPermissionAPI) permissionControl(selected string) Object {
	mode := "ask"
	if selected == "reignhub:full-access" {
		mode = "full"
	}
	return Object{
		"id": "acp:mode", "kind": "permission", "label": "权限",
		"selected": selected, "selectedPermission": mode,
		"choices": []Object{
			{"id": "default", "label": "请求批准", "permissionMode": "ask"},
			{"id": "reignhub:full-access", "label": "完全访问", "permissionMode": "full", "fullAccess": true},
		},
	}
}

func (f *agyFirstPermissionAPI) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "provider") == "antigravity" {
		session := str(r, "session")
		switch str(r, "method") {
		case "models":
			return []Object{{"id": "gemini-neon", "name": "Gemini Neon", "default": true}}, nil
		case "composer.settings":
			if session == "" {
				return []Object{f.permissionControl("")}, nil
			}
			f.settingsReads.Add(1)
			selected := "default"
			if f.configured.Load() {
				selected = "reignhub:full-access"
			}
			return []Object{f.permissionControl(selected)}, nil
		case "composer.configure":
			select {
			case f.configureStarted <- struct{}{}:
			default:
			}
			select {
			case err := <-f.configureRelease:
				if err == nil {
					f.configured.Store(true)
				}
				return nil, err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		case "send":
			f.sends.Add(1)
			return Object{"turn": Object{"id": "t1"}}, nil
		}
	}
	return f.projectCreationAPI.Call(ctx, method, p, target, r)
}

func TestFirstMessagePreservesFullAccessPermissionWhileConfiguring(t *testing.T) {
	for _, tc := range []struct {
		name          string
		width         core.Points
		failConfigure bool
	}{
		{"phone-success-keeps-full-access", 390, false},
		{"desktop-success-keeps-warning-color", 1024, false},
		{"phone-failure-reverts-to-host", 390, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &agyFirstPermissionAPI{
				projectCreationAPI: &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 2)},
				configureStarted:   make(chan struct{}, 1),
				configureRelease:   make(chan error, 1),
			}
			var s *State
			var warningColor core.Color
			env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN", Dark: true}
			if tc.width < 650 {
				env.OS, env.Idiom = core.OSAndroid, core.IdiomPhone
			}
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = workspaceLayoutFixture(cx)
				s.api = f
				s.setAppearance("dark")
				w := s.workspaces["remote"]
				w.providers = append(w.providers, Object{
					"id": "antigravity", "name": "Antigravity", "enabled": true, "state": "ready",
					"capabilities": Object{"create": true, "send": true, "composerSettings": true},
				})
				s.workspaces["remote"] = w
				warningColor = cx.Palette().Warning
				return s.workspaceView(cx)
			}, nsgotest.Size(tc.width, 844), nsgotest.Environment(env))

			assertFullAccess := func(stage string) {
				t.Helper()
				const sel = "id:composer-setting-acp:mode"
				if !app.Exists(sel) || !app.Exists("id:permission-glyph") {
					t.Fatalf("%s: permission trigger disappeared", stage)
				}
				if got := app.Find(sel).Props.Label; got != "完全访问" {
					t.Fatalf("%s: permission trigger reverted to %q", stage, got)
				}
				if tc.width >= 650 {
					if got := app.Find(sel + " >> text:完全访问").TextStyle.Color; got != warningColor {
						t.Fatalf("%s: desktop full-access label color=%v want=%v", stage, got, warningColor)
					}
				}
			}

			app.Post(func() {
				s.selectSession(s.newProjectDraft(projectLocation{Target: "remote", Provider: "antigravity", Path: "/remote/reignhub"}))
			})
			app.WaitFor("id:chat-input", time.Second)
			app.Type("id:chat-input", "检查权限图标是否会闪烁")
			app.WaitFor("id:composer-setting-acp:mode", time.Second)
			app.Post(func() {
				d := s.projectDraft(s.selected)
				d.PermissionControl, d.Permission = "acp:mode", "reignhub:full-access"
				s.updateProjectEffort(d)
				s.changed()
			})
			app.WaitUntil(time.Second, func() bool {
				return app.Exists("id:composer-setting-acp:mode") && app.Find("id:composer-setting-acp:mode").Props.Label == "完全访问"
			})
			assertFullAccess("before-send")

			app.Press("id:send-message")
			app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
			(<-f.writes).result <- nil

			app.WaitUntil(time.Second, func() bool { return len(f.configureStarted) == 1 })
			<-f.configureStarted
			// Simulate a stream settings notice arriving while full-access relaunch is still in flight.
			app.Post(func() {
				s.composerControlsRevision++
				s.changed()
			})
			app.Settle()

			if f.settingsReads.Load() != 0 {
				t.Fatalf("watchComposerControls polled unconfigured session %d times during first-settings", f.settingsReads.Load())
			}
			assertFullAccess("during-configure")
			if got := s.loadSessionPermissions("remote", "antigravity", "created"); len(got) != 0 {
				t.Fatal("persisted unconfirmed full-access permissions before host confirmation")
			}

			if tc.failConfigure {
				f.configureRelease <- errors.New("full access launch failed")
				app.WaitUntil(time.Second, func() bool {
					return app.Exists("id:composer-setting-acp:mode") && app.Find("id:composer-setting-acp:mode").Props.Label == "请求批准"
				})
				if f.sends.Load() != 0 {
					t.Fatal("failed permission setup still sent the first message")
				}
				return
			}

			f.configureRelease <- nil
			app.WaitUntil(time.Second, func() bool { return f.sends.Load() == 1 })
			app.Settle()
			if tc.width < 650 {
				app.Press("id:chat-input")
				app.WaitFor("id:composer-setting-acp:mode", time.Second)
			}
			assertFullAccess("after-send")
			if saved := s.loadSessionPermissions("remote", "antigravity", "created"); len(saved) == 0 || str(saved[0], "selected") != "reignhub:full-access" {
				t.Fatalf("confirmed permission was not persisted: %+v", saved)
			}
		})
	}
}
