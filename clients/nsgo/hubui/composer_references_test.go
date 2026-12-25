package hubui

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type referenceFixture struct {
	*demoAPI
	sends    chan Object
	failNext atomic.Bool
	profiles []control.ComposerTarget
}

func (f *referenceFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "host.delegation.profile.save" {
		return swarm.Profile{ID: strings.Repeat("b", 32), Revision: strings.Repeat("c", 32), Name: str(p, "name"),
			Device: str(p, "device"), Agent: str(p, "agent"), Role: str(p, "role")}, nil
	}
	if method == "client.call" {
		switch str(r, "method") {
		case "composer.files":
			if str(r, "text") == "comp" && f.failNext.Swap(false) {
				return nil, errors.New("fixture unavailable")
			}
			return Object{"items": []Object{{"path": "clients/nsgo/hubui/composer.go"}, {"path": "docs/engineering/frontend-design.md"}, {"path": "internal/control", "directory": true}}}, nil
		case "composer.profileRoutes":
			return []string{swarm.OwnerKey("relay", "owner")}, nil
		case "composer.profiles":
			if target == "slow" {
				<-ctx.Done()
				return nil, ctx.Err()
			}
			if target != "air" || str(r, "session") != "" || r["options"] != nil {
				return nil, errors.New("unexpected discovery")
			}
			return f.profiles, nil
		case "composer.targets":
			return append([]control.ComposerTarget{
				{Device: "local", Agent: "codex-app", Name: "Codex"}, {Device: "peer", Agent: "claude-code", Name: "Claude Code", Label: "Mac mini"},
				{Device: "peer", Label: "Mac mini"}, {Device: "desktop", Label: "Office PC", Offline: true},
			}, f.profiles...), nil
		case "composer.resources":
			return []Object{{"name": "code-review", "kind": "skill", "path": "/workspace/.agents/skills/code-review/SKILL.md"}, {"name": "Figma", "kind": "mcp"}, {"name": "get_design_context", "kind": "tool", "server": "Figma"}}, nil
		case "send":
			f.sends <- r
			return nil, nil
		}
	}
	return f.demoAPI.Call(ctx, method, p, target, r)
}

func startReferenceFixture(t *testing.T, phone bool) (*nsgotest.App, *State, *referenceFixture) {
	t.Helper()
	return startTargetFixture(t, phone, "demo-device")
}

func startTargetFixture(t *testing.T, phone bool, target string, profiles ...control.ComposerTarget) (*nsgotest.App, *State, *referenceFixture) {
	t.Helper()
	f := &referenceFixture{demoAPI: newDemoAPI(), sends: make(chan Object, 2), profiles: profiles}
	var s *State
	width := choose(phone, core.Points(320), 920)
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
	if phone {
		env.OS, env.Idiom, env.Dark = core.OSAndroid, core.IdiomPhone, true
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.applyColors()
		s.setAppearance(choose(phone, "dark", "light"))
		s.width.Set(width)
		s.target = target
		s.devices = []Object{{"id": s.target, "name": "Studio", "connected": true}}
		s.selected = Object{"id": "fixture", "providerId": "codex-app", "title": "输入框快捷引用", "cwd": "/workspace"}
		s.providers = []Object{{"id": "codex-app", "capabilities": Object{"imageInput": true, "send": true}}}
		s.applyCataloguePage("codex-app", []Object{s.selected}, false)
		s.setTranscript(outgoingTranscript(Object{"id": "answer", "role": "assistant", "text": "可以选择文件，也可以指定协作设备。"}))
		return core.View{Style: fill, StyleFunc: func() core.Style { return core.Style{Background: palette(cx).background} }, Children: []core.Node{
			s.conversation(cx, true), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) }),
		}}
	}, nsgotest.Size(width, 720), nsgotest.Environment(env))
	app.WaitFor("id:chat-input", time.Second)
	return app, s, f
}

func TestReferenceComposer(t *testing.T) {
	app, s, f := startReferenceFixture(t, false)
	const field = "id:chat-input"
	app.Type(field, "请检查 @comp")
	app.WaitFor("id:reference-option-0", 2*time.Second)
	app.Screenshot("ref-files")
	app.Key("tab")
	app.WaitFor("id:reference-chip-file", time.Second)
	app.Type(field, " 让 #")
	app.WaitFor("id:reference-option-1", time.Second)
	app.Key("down")
	app.Screenshot("ref-targets")
	app.Key("enter")
	app.WaitFor("id:reference-chip-agent", time.Second)
	app.Type(field, " 使用 $code")
	app.WaitFor("id:reference-option-0", time.Second)
	app.Key("enter")
	app.WaitFor("id:reference-chip-skill", time.Second)
	app.Type(field, " 和 $")
	app.WaitFor("id:reference-option-2", time.Second)
	app.Screenshot("ref-resources")
	app.Key("up")
	app.Key("enter")
	app.WaitFor("id:reference-chip-tool", time.Second)
	if len(f.sends) != 0 {
		t.Fatal("accepting a suggestion submitted a message")
	}
	raw := previewValue(app, func() string { return s.draft.GetUntracked() })
	if !strings.Contains(raw, "#Claude Code · Mac mini") || !strings.Contains(raw, "$MCP/Figma/get_design_context") {
		t.Fatalf("wrong selected draft %q", raw)
	}
	app.Key("enter")
	app.WaitUntil(time.Second, func() bool { return len(f.sends) > 0 })
	req := <-f.sends
	if len(req["targets"].([]control.ComposerTarget)) != 1 || !strings.Contains(str(req, "text"), "clients/nsgo/hubui/composer.go") || !strings.Contains(str(req, "text"), "device=\"peer\"") || req["resources"] == nil {
		t.Fatalf("lost references: %v", req)
	}
	app.WaitUntil(time.Second, func() bool { return !app.Exists("id:reference-chip-skill") })
}

func TestReferencePhone(t *testing.T) {
	app, _, _ := startReferenceFixture(t, true)
	app.Press("id:attach-files")
	app.WaitFor("id:reference-files", time.Second)
	app.Screenshot("ref-add-phone")
	app.Press("id:reference-files")
	app.WaitFor("id:reference-option-2", time.Second)
	app.Screenshot("ref-files-phone")
	app.Press("id:reference-option-2")
	app.WaitFor("id:reference-chip-folder", time.Second)
	app.Type("id:chat-input", " 请在 #")
	app.WaitFor("id:reference-option-2", time.Second)
	app.Screenshot("ref-targets-phone")
}

func TestReferencePhoneMenuRestoresFocus(t *testing.T) {
	app, s, f := startReferenceFixture(t, true)
	for _, step := range []struct{ menu, chip, symbol string }{
		{"files", "file", "@"}, {"targets", "agent", "#"}, {"resources", "skill", "$"},
	} {
		// The native keyboard can lose focus when the add menu opens.
		app.Press("id:attach-files")
		app.WaitFor("id:reference-"+step.menu, time.Second)
		app.Post(func() { s.composerRef.Blur() })
		app.WaitUntil(time.Second, func() bool { return !previewValue(app, s.composerRef.HoldsFocus) })
		before := previewValue(app, s.draft.GetUntracked)
		app.Press("id:reference-" + step.menu)
		app.WaitFor("id:reference-option-0", time.Second)
		want := strings.TrimSpace(before + " " + step.symbol)
		if got := previewValue(app, s.draft.GetUntracked); got != want {
			t.Fatalf("menu %s inserted %q, want %q", step.menu, got, want)
		}
		app.Press("id:reference-option-0")
		app.WaitFor("id:reference-chip-"+step.chip, time.Second)
	}
	if len(f.sends) != 0 {
		t.Fatal("menu sent a message")
	}
}

func TestReferenceDraftRoundTrip(t *testing.T) {
	refs := composerReferences{{Offset: len("看🙂"), Host: "local", Workspace: "/work", Kind: "file", Label: "@x.go", Path: "nested/x.go"}}
	const text = "看🙂@x.go 和 @x.go"
	var restored composerReferences
	if err := json.Unmarshal(refs.encode(), &restored); err != nil {
		t.Fatal(err)
	}
	got, r := splitReferenceDraft(restored.draft(text))
	if got != text || len(r) != 1 || r.prompt(got).text != "看🙂@\"nested/x.go\" 和 @x.go" || r.match(composerDestination{host: "other", path: "/work"}) {
		t.Fatalf("bad draft: %q %+v", got, r)
	}
}

func TestReferenceReplaceAndDismiss(t *testing.T) {
	app, s, f := startReferenceFixture(t, false)
	const field = "id:chat-input"
	// A native edit can include supplementary characters even on platforms
	// whose simulated hardware keyboard has no key for an emoji.
	app.Type(field, "试")
	app.Post(func() { s.composerRef.InsertText("🙂 @") })
	app.WaitFor("id:reference-option-1", time.Second)
	app.Key("enter")
	app.WaitFor("id:reference-chip-file", time.Second)
	app.Press("id:reference-chip-file")
	app.WaitFor("id:reference-option-2", time.Second)
	app.Key("up")
	app.Key("enter")
	app.WaitFor("id:reference-chip-folder", time.Second)
	app.Key("backspace")
	app.WaitForGone("id:reference-chip-folder", time.Second)
	if text := previewValue(app, s.draft.GetUntracked); text != "试🙂 " {
		t.Fatalf("atomic deletion gave %q", text)
	}
	// A recently picked folder must stay below both files.
	app.Type(field, "@")
	app.WaitFor("id:reference-option-2", time.Second)
	app.Key("down")
	app.Key("enter")
	app.WaitFor("id:reference-chip-file", time.Second)
	if got := previewValue(app, s.draft.GetUntracked); got != "试🙂 @frontend-design.md" {
		t.Fatalf("recent folder displaced a file: %q", got)
	}
	app.Key("backspace")
	app.WaitForGone("id:reference-chip-file", time.Second)
	app.Type(field, "#")
	app.WaitFor("id:reference-option-0", time.Second)
	app.Key("escape")
	app.WaitForGone("id:reference-list", time.Second)
	if len(f.sends) != 0 || previewValue(app, s.draft.GetUntracked) != "试🙂 #" {
		t.Fatal("dismissing changed draft or sent it")
	}
}

func TestReferenceBoundaries(t *testing.T) {
	for _, q := range [][3]string{{"contact me", "@", "example.org"}, {"echo ", "$", "HOME"}, {"", "#", "#"}, {"", "$", "{USER}"}, {"`", "@", "file"}, {"\n```sh\n", "$", "cwd"}} {
		if referenceQueryAllowed(q[0], q[1], q[2]) {
			t.Errorf("triggered for %q", q)
		}
	}
	for _, q := range [][3]string{{"打开", "@", "文件"}, {"use ", "#", "mac"}, {"", "$", "review"}} {
		if !referenceQueryAllowed(q[0], q[1], q[2]) {
			t.Errorf("no trigger for %q", q)
		}
	}
}

func TestReferenceRetry(t *testing.T) {
	app, s, f := startReferenceFixture(t, false)
	f.failNext.Store(true)
	app.Type("id:chat-input", "check @comp")
	app.WaitFor("id:reference-retry", 2*time.Second)
	app.Key("enter")
	app.WaitFor("id:reference-option-0", 2*time.Second)
	app.Key("tab")
	app.WaitFor("id:reference-chip-file", time.Second)
	if len(f.sends) != 0 || previewValue(app, s.draft.GetUntracked) != "check @composer.go" {
		t.Fatal("retry changed the draft or sent a request")
	}
}

func TestReferenceProfilePicker(t *testing.T)      { checkProfilePicker(t, false) }
func TestReferenceProfilePickerPhone(t *testing.T) { checkProfilePicker(t, true) }
func checkProfilePicker(t *testing.T, phone bool) {
	t.Helper()
	p := swarm.Profile{ID: strings.Repeat("1", 32), Revision: strings.Repeat("2", 32),
		Name: "设计评审", Device: "local", Agent: "claude-code", AgentName: "Claude Code",
		Model: "opus", ModelName: "Opus", Effort: "high", Role: "private instructions"}
	offline := p
	offline.ID, offline.Name, offline.Offline = strings.Repeat("3", 32), "界面走查", true
	name := choose(phone, "phone", "desktop")
	app, s, f := startTargetFixture(t, phone, choose(phone, "demo-device", "local"), control.ProfileTarget(offline), control.ProfileTarget(p))
	app.Type("id:chat-input", "让 #")
	app.WaitFor("id:reference-option-1", time.Second)
	app.Screenshot("ref-profiles-" + name)
	if app.Exists("id:reference-profile-manage") == phone {
		t.Fatal("management must be available only on the issuing desktop")
	}
	app.Key("enter")
	app.WaitFor("id:reference-chip-profile", time.Second)
	if got := previewValue(app, s.draft.GetUntracked); got != "让 #设计评审" {
		t.Fatalf("selected disabled row or lost profile name: %q", got)
	}
	app.Press("id:reference-chip-profile")
	app.WaitFor("id:reference-option-1", time.Second)
	app.Key("down")
	if !phone {
		app.Key("down") // skip Manage
	}
	app.Key("enter")
	app.WaitFor("id:reference-chip-agent", time.Second)
	app.Key("backspace")
	app.WaitForGone("id:reference-chip-agent", time.Second)
	app.Type("id:chat-input", "#opus")
	app.WaitFor("id:reference-option-0", time.Second)
	app.Key("tab")
	app.WaitFor("id:reference-chip-profile", time.Second)
	app.Key("backspace")
	app.WaitForGone("id:reference-chip-profile", time.Second)
	if got := previewValue(app, s.draft.GetUntracked); got != "让 " || len(f.sends) > 0 {
		t.Fatalf("profile removal changed the draft or sent a message: %q", got)
	}
}

func TestReferenceProfilePrompt(t *testing.T) {
	p := swarm.Profile{ID: strings.Repeat("1", 32), Revision: strings.Repeat("2", 32), Name: "Planner",
		Device: "https://relay.example|host", Agent: "pi", Model: "private-model", Effort: "high", Role: "internal role"}
	r := profileReference(control.ProfileTarget(p))
	r.Host = "local"
	var restored composerReferences
	if err := json.Unmarshal(composerReferences{r}.encode(), &restored); err != nil {
		t.Fatal(err)
	}
	text := "#Planner and #Planner"
	prompt := restored.prompt(text)
	body := prompt.text
	extra := Object{}
	restored.apply(extra, prompt.spans)
	targets := extra["targets"].([]control.ComposerTarget)
	if len(targets) != 1 || targets[0].Profile != p.Ref() || strings.Count(body, "agent run --profile "+p.Ref()) != 1 ||
		!strings.HasSuffix(body, " and #Planner") || strings.Contains(body, p.Model) || strings.Contains(body, p.Role) ||
		!strings.Contains(body, p.Device) || !strings.Contains(body, "agent=\"pi\"") {
		t.Fatalf("profile projection lost identity or expanded plain text: %s", body)
	}
}

func TestReferenceCreateProfile(t *testing.T) {
	app, s, f := startTargetFixture(t, false, "local")
	upload := &Upload{Name: "draft.txt", ID: "file", MIME: "text/plain", Status: "ready"}
	app.Post(func() {
		s.uploads = []*Upload{upload}
		s.changed()
	})
	app.Type("id:chat-input", "检查  的改动")
	app.Post(func() { s.composerRef.SetSelection(3, 3) })
	app.Settle()
	app.Post(func() { s.composerRef.InsertText("#") })
	app.WaitFor("id:reference-profile-create", time.Second)
	app.Screenshot("ref-profile-empty")
	app.Press("id:reference-profile-create")
	app.WaitFor("id:profile-cancel", time.Second)
	app.Press("id:profile-cancel")
	app.WaitUntil(time.Second, func() bool { return previewValue(app, s.composerRef.HoldsFocus) })
	if got := previewValue(app, s.draft.GetUntracked); got != "检查 # 的改动" {
		t.Fatalf("cancel changed text: %q", got)
	}
	app.Key("backspace")
	app.Post(func() { s.composerRef.InsertText("#DesignQA") })
	app.WaitFor("id:reference-profile-create", time.Second)
	app.Screenshot("ref-profile-query")
	app.Key("enter")
	app.WaitFor("id:profile-save", time.Second)
	app.WaitUntil(time.Second, func() bool { return !app.Find("id:profile-save").Props.Disabled })
	app.Press("id:profile-save")
	app.WaitFor("id:reference-chip-profile", 2*time.Second)
	if got := previewValue(app, s.draft.GetUntracked); got != "检查 #DesignQA 的改动" {
		t.Fatalf("wrong insertion point or changed case: %q", got)
	}
	if len(f.sends) != 0 || !previewValue(app, func() bool {
		return s.composerRef.HoldsFocus() && len(s.uploads) == 1 && s.uploads[0] == upload
	}) {
		t.Fatal("creating a profile sent a message, lost focus or dropped attachments")
	}
	app.Key("enter")
	app.WaitUntil(time.Second, func() bool { return len(f.sends) > 0 })
	req := <-f.sends
	targets := req["targets"].([]control.ComposerTarget)
	if len(targets) != 1 || !swarm.ValidRef(targets[0].Profile) || !strings.Contains(str(req, "text"), "--profile "+targets[0].Profile) {
		t.Fatalf("created reference lost in send: %+v", req)
	}
}

func TestReferenceProfilesDisabled(t *testing.T) {
	app, s, f := startTargetFixture(t, false, "local")
	app.Post(func() {
		s.host = Object{"delegationEnabled": false}
		s.devices = append(s.devices, Object{"id": "peer", "platform": "darwin", "connected": true})
		s.changed()
	})
	app.Type("id:chat-input", "请 #")
	app.WaitFor("id:reference-profile-manage", time.Second)
	if app.Exists("id:reference-profile-create") || !app.Exists("id:host-platform-peer") || app.Exists("id:reference-option-2") {
		t.Fatal("expected a settings shortcut and independent Device Link choices")
	}
	app.Press("id:reference-profile-manage")
	app.WaitFor("id:delegation-enabled", time.Second)
	if previewValue(app, s.draft.GetUntracked) != "请 #" || len(f.sends) > 0 {
		t.Fatal("opening settings changed the draft or sent a message")
	}
}

func TestMultipleProfilePlanReferences(t *testing.T) {
	a := swarm.Profile{ID: strings.Repeat("a", 32), Revision: strings.Repeat("1", 32), Name: "Review", Agent: "codex-app", Device: "local", Role: "private"}
	b := swarm.Profile{ID: strings.Repeat("b", 32), Revision: strings.Repeat("2", 32), Name: "Test", Agent: "pi", Device: "peer"}
	first, second := profileReference(control.ProfileTarget(a)), profileReference(control.ProfileTarget(b))
	second.Offset = len(first.Label) + 1
	text := composerReferences{first, second}.prompt(first.Label + " " + second.Label).text
	for _, p := range []swarm.Profile{a, b} {
		if !strings.Contains(text, "agent plan route --profile "+p.Ref()+" auto") || strings.Contains(text, "agent run") || strings.Contains(text, a.Role) {
			t.Fatal("wrong plan reference", text)
		}
	}
}

func TestPeerProfilePicker(t *testing.T)      { checkPeerProfilePicker(t, false) }
func TestPeerProfilePickerPhone(t *testing.T) { checkPeerProfilePicker(t, true) }
func checkPeerProfilePicker(t *testing.T, phone bool) {
	p := swarm.Profile{ID: strings.Repeat("1", 32), Revision: strings.Repeat("2", 32), Name: "界面评审", Agent: "codex-app", AgentName: "Codex", Device: "local", Role: "private"}
	app, s, _ := startTargetFixture(t, phone, "demo-device", control.ProfileTarget(p))
	app.Post(func() {
		s.devices = append(s.devices, Object{"id": "air", "name": "Air", "service": "relay", "public": "owner", "connected": true, "delegationEnabled": true}, Object{"id": "off", "service": "relay", "public": "off", "connected": true, "delegationEnabled": false})
		s.changed()
	})
	app.Type("id:chat-input", "#界面")
	app.WaitFor("id:reference-option-1", 2*time.Second)
	app.Screenshot("peer-profiles-" + choose(phone, "phone", "desktop"))
	app.Key("down")
	app.Key("enter")
	app.WaitFor("id:reference-chip-profile", time.Second)
	got := previewValue(app, func() string { return s.references(false).prompt(s.draft.GetUntracked()).text })
	if !strings.Contains(got, p.Ref()+"."+swarm.OwnerKey("relay", "owner")) || strings.Contains(got, p.Role) {
		t.Fatal(got)
	}
	if n := previewValue(app, func() int { return len(s.profileSources("demo-device")) }); n != 1 {
		t.Fatal("disabled device listed", n)
	}
	app.Key("backspace")
	app.WaitForGone("id:reference-chip-profile", time.Second)
	app.Post(func() { s.devices[1]["delegationEnabled"] = false; s.changed() })
	app.Type("id:chat-input", "#界面")
	app.WaitFor("id:reference-option-0", time.Second)
	if app.Exists("id:reference-option-1") {
		t.Fatal("disabled owner still listed")
	}
}

func TestPeerProfileTimeout(t *testing.T) {
	p := control.ComposerTarget{Device: "local", Name: "review", Profile: strings.Repeat("a", 32) + "." + strings.Repeat("b", 32)}
	api := &referenceFixture{profiles: []control.ComposerTarget{p}}
	raw, _ := json.Marshal(profileCache{"offline", api.profiles})
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	peers := readPeerProfiles(ctx, api, "parent", []profileSource{
		{id: "slow", key: "slow", online: true}, {id: "air", key: swarm.OwnerKey("relay", "owner"), online: true}, {id: "offline", key: "offline", cached: string(raw)}, {id: "changed", key: "changed", cached: string(raw)},
	})
	if len(peers) != 4 || peers[0].fresh || !peers[1].reachable || len(peers[2].targets) != 1 || peers[2].reachable || len(peers[3].targets) != 0 {
		t.Fatal(peers)
	}
}

func TestReferenceDevicePlatforms(t *testing.T)      { checkDevicePlatforms(t, false) }
func TestReferenceDevicePlatformsPhone(t *testing.T) { checkDevicePlatforms(t, true) }
func checkDevicePlatforms(t *testing.T, phone bool) {
	app, s, _ := startTargetFixture(t, phone, "local", control.ComposerTarget{Device: "win", Label: "Office Windows"}, control.ComposerTarget{Device: "old", Label: "Office Windows", Offline: true})
	app.Post(func() {
		s.host = Object{"delegationEnabled": false}
		s.devices = append(s.devices, Object{"id": "peer", "platform": "darwin", "connected": true}, Object{"id": "win", "platform": "windows", "connected": true})
		s.changed()
	})
	app.Type("id:chat-input", "#")
	app.WaitFor("id:host-platform-win", time.Second)
	if !app.Exists("id:host-platform-peer") || app.Exists("id:host-platform-old") || app.Exists("id:host-platform-desktop") {
		t.Fatal("unexpected device list")
	}
	app.Screenshot("ref-device-" + choose(phone, "phone", "desktop"))
	app.Post(func() { s.devices[2]["connected"] = false; s.changed() })
	app.WaitForGone("id:host-platform-win", time.Second)
}
