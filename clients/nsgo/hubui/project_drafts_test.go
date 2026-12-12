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
	f := &projectCreationAPI{staticWorkspaceAPI: &staticWorkspaceAPI{newDemoAPI()}, writes: make(chan questionSubmission, 3)}
	var s *State
	var previous Object
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.api = f
		previous = s.selected
		return s.workspaceView(cx)
	}, nsgotest.Size(1024, 800), nsgotest.Environment(core.Environment{Locale: "zh-CN"}))
	app.Post(func() {
		s.selectSession(s.newProjectDraft(projectLocation{Target: "remote", Provider: "pi", Path: "/fixture/project"}))
	})
	app.WaitUntil(time.Second, func() bool { return s.projectDraft(s.selected) != nil && s.canSubmitMessage() })
	app.Type("id:chat-input", "keep after disconnect")
	app.WaitUntil(time.Second, func() bool { return s.canSend() })
	app.Press("id:send-message")
	app.WaitUntil(time.Second, func() bool { return len(f.writes) == 1 })
	w := <-f.writes
	w.result <- context.DeadlineExceeded
	app.WaitFor("id:error-banner", time.Second)
	app.Post(func() {
		row := s.selected
		s.selectSession(previous)
		s.loadProjectDrafts()
		s.selectSession(row)
		s.send("send")
	})
	app.Settle()
	d := s.projectDraft(s.selected)
	if d == nil || !d.Creating || s.canSend() || len(f.writes) != 0 || app.Find("id:chat-input").Text != "keep after disconnect" {
		t.Fatal("lost unknown-create fence or draft on reopen")
	}
}
