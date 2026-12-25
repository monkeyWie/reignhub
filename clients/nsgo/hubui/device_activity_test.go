package hubui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/clients/nsgo/hubui/locales"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDeviceLinkLight(t *testing.T) { testDeviceLinkPanel(t, "light", false) }
func TestDeviceLinkDark(t *testing.T)  { testDeviceLinkPanel(t, "dark", false) }
func TestDeviceLinkPhone(t *testing.T) { testDeviceLinkPanel(t, "light", true) }

func testDeviceLinkPanel(t *testing.T, theme string, phone bool) {
	updates := make(chan Object, 4)
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}
	size := nsgotest.Size(1090, 740)
	shot := "device-link-" + theme
	if phone {
		env = core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone, Locale: "zh-CN"}
		size = nsgotest.Size(320, 640)
		shot = "device-link-phone"
	}
	// Only a paired controller receives the phone fixture. Its own local
	// filesystem must never be used to reveal the source's downloaded file.
	session := "build"
	agent := "codex-app"
	if phone {
		session = "review"
		agent = "claude-code"
	}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.setAppearance(theme)
		s.devices[1]["platform"] = "linux"
		s.host["delegationEnabled"] = false
		s.host["deviceLinkEnabled"] = false
		s.selected = s.sessions[0]
		s.api = &delegationFeed{API: s.api, updates: updates}
		if phone {
			s.api = &remoteDelegationFeed{API: s.api, updates: updates}
			s.selected = s.sessions[1]
			s.target = "remote"
		}
		s.selected["status"] = "completed"
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "completed", "items": []Object{
			{"id": "question", "role": "user", "text": "把安装包传到测试机，检查版本并取回日志。"},
			{"id": "answer", "role": "assistant", "text": "安装包已校验，版本检查通过。正在取回测试日志。"},
		}}}}
		s.rebuildMessages()
		s.observeAgentActivity()
		return s.workspaceView(cx)
	}, size, nsgotest.Environment(env))
	operation := func(id, kind, name string, created int) Object {
		return Object{"id": id, "parentAgent": agent, "parentSession": session, "parentTurn": "fixture", "kind": kind, "target": choose(phone, "other", "remote"), "deviceName": "Linux Studio", "platform": "linux", "name": name, "state": "completed", "order": created, "created": created}
	}
	push := operation("upload", "push", "ReignHub-1.4.0-linux-x86_64-release-candidate.tar.gz", 1000)
	push["size"], push["sha256"] = 182_000_000, strings.Repeat("a", 64)
	exec := operation("command", "exec", "powershell.exe …", 2000)
	exec["exitCode"], exec["finished"] = 0, 6200
	pull := operation("logs", "pull", "test-results.log", 7000)
	pull["state"], pull["size"], pull["done"] = "running", 10_000_000, 4_200_000
	other := operation("unrelated", "push", "private.txt", 1)
	other["parentSession"] = "other"
	var links []Object
	if !phone {
		links = []Object{{"id": "child", "profileName": "Linux 回归测试", "parentAgent": agent, "parentSession": session, "parentTurn": "fixture", "agent": "claude-code", "target": "remote", "session": "review", "state": "completed"}}
	}
	// Start with Agent Swarm disabled. Later snapshots include both sources
	// of work, in changing input order, with one shared turn row.
	updates <- Object{"revision": "1", "operations": []Object{pull, exec, push, other}}
	const toggle = "device-link-toggle-upload"
	const panel = "id:device-link-upload"
	app.WaitFor(panel+" >> text:42%", 3*time.Second)
	app.Find(panel + " >> text:Linux Studio")
	checkHeader := func() {
		t.Helper()
		button := app.Find("id:" + toggle)
		header := globalBounds(button)
		badge := globalBounds(app.Find("id:device-status-upload"))
		delta := badge.Origin.Y + badge.Size.Height/2 - header.Origin.Y - header.Size.Height/2
		if delta < -1 || delta > 1 || header.Size.Height+2 != activityCardHeight {
			t.Fatalf("device header %v, status %v", header, badge)
		}
		if app.Exists("id:device-chevron-upload") || !button.Props.Expanded && globalBounds(app.Find(panel)).Size.Height != activityCardHeight {
			t.Fatal("unexpected device disclosure or collapsed height")
		}
	}
	checkHeader()
	if app.Exists("id:device-operation-command") || app.Exists("id:device-link-unrelated") || app.Exists("id:device-link-logs") {
		t.Fatal("unexpected disclosure or grouping")
	}
	checkDelegationAlignment(t, app, panel)
	app.Press("id:" + toggle)
	app.WaitFor("id:device-progress-logs", time.Second)
	app.Find("id:device-dot-logs-running")
	app.Find("id:device-dot-command-completed")
	if name := app.Find("id:device-operation-command >> text:powershell.exe").Text; name != "powershell.exe" || strings.Contains(app.Find("id:device-operation-command").Props.Label, "…") {
		t.Fatal("hidden command arguments left a placeholder", name)
	}
	app.Find("text:退出码 0 · 4.2 秒")
	app.Find("text:182.0 MB · SHA-256 已校验")
	app.Find("id:controller-platform-linux")
	updates <- Object{"revision": "2", "links": links, "operations": []Object{exec, push, pull}}
	if !phone {
		app.WaitFor("id:delegation-child", time.Second)
		if theme == "dark" {
			child := copyObject(links[0])
			delete(child, "profileName")
			child["state"] = "unconfirmed"
			links = []Object{child}
		}
	}
	app.Advance(250 * time.Millisecond)
	if phone {
		bounds := globalBounds(app.Find(panel))
		bar := globalBounds(app.Find("id:delegation-bar-fixture"))
		if bounds.Size.Width != bar.Size.Width {
			t.Fatalf("phone layout %v vs %v", bounds, bar)
		}
	}
	checkHeader()
	app.Screenshot(shot + "-progress")
	path := "/tmp/test-results.log"
	if nsgotest.Target() == "" {
		path = filepath.Join(t.TempDir(), "test-results.log")
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	saved := copyObject(pull)
	saved["state"], saved["done"], saved["sha256"], saved["path"] = "completed", 10_000_000, strings.Repeat("b", 64), path
	updates <- Object{"revision": "3", "links": links, "operations": []Object{saved, push, exec}}
	app.WaitFor("text:10.0 MB · SHA-256 已校验", time.Second)
	app.Advance(250 * time.Millisecond)
	if app.Exists("id:device-progress-logs") || !app.Find("id:"+toggle).Props.Expanded || app.Exists("id:device-reveal-upload") {
		t.Fatal("progress update reset the card or exposed the wrong file")
	}
	if phone {
		if app.Exists("id:device-reveal-logs") {
			t.Fatal("remote path usable on phone")
		}
	} else {
		app.Find("id:device-reveal-logs")
		if nsgotest.Target() == "" {
			app.Press("id:device-reveal-logs")
			app.WaitUntil(time.Second, func() bool { return len(app.RevealedFiles) == 1 })
			if len(app.RevealedFiles) != 1 || app.RevealedFiles[0] != path {
				t.Fatal("wrong revealed download", app.RevealedFiles)
			}
		}
	}
	app.Find("id:device-dot-logs-completed")
	checkHeader()
	app.Screenshot(shot + "-complete")
	app.Press("id:" + toggle)
	app.Settle()
	if app.Exists("id:device-operation-command") || app.Find("id:"+toggle).Props.Expanded {
		t.Fatal("details remained open")
	}
	checkHeader()
	if !phone {
		child := globalBounds(app.Find("id:delegation-child"))
		device := globalBounds(app.Find(panel))
		if child.Size.Height != device.Size.Height || child.Origin.Y != device.Origin.Y {
			t.Fatalf("misaligned cards: %v %v", child, device)
		}
	}
	app.Screenshot(shot + "-collapsed")
	failed := copyObject(exec)
	failed["state"], failed["exitCode"] = "failed", 1
	updates <- Object{"revision": "failure", "links": links, "operations": []Object{saved, push, failed}}
	app.Press("id:" + toggle)
	app.WaitFor("id:device-dot-command-failed", time.Second)
	checkHeader()
	app.Screenshot(shot + "-failure")
	updates <- Object{"revision": "4"}
	app.WaitUntil(time.Second, func() bool { return !app.Exists(panel) })
}

func TestDeviceLinkResults(t *testing.T) {
	l := locales.In("en")
	if got := operationSummary(l, []Object{{"kind": "exec", "name": "powershell.exe …"}}); got != "powershell.exe" {
		t.Fatal("unexpected command summary", got)
	}
	if got := operationName(Object{"kind": "pull", "name": "Report …"}); got != "Report …" {
		t.Fatal("changed transfer filename", got)
	}
	ops := []Object{{"kind": "exec", "state": "completed", "name": "pwd"}, {"kind": "pull", "state": "failed", "failure": "denied"}}
	if got := operationSummary(l, ops); got != "1 download · 1 command" {
		t.Fatal(got)
	}
	if state, _ := operationStatus(l, ops); state != "failed" || operationDetail(l, ops[1]) != "Device Link is off on the other computer" {
		t.Fatal("denied outcome missing")
	}
	ops = append(ops, Object{"kind": "exec", "state": "unconfirmed"})
	if state, _ := operationStatus(l, ops); state != "unconfirmed" || !strings.Contains(operationDetail(l, ops[2]), "Check the destination") {
		t.Fatal("uncertain write hidden")
	}
	if got := operationDetail(l, Object{"kind": "exec", "state": "failed", "exitCode": 1, "created": 100, "finished": 140, "truncated": true}); got != "Exit code 1 · 40 ms · Output truncated" {
		t.Fatal(got)
	}
}

func TestDeviceLinkMultipleDeviceRecovery(t *testing.T) {
	updates := make(chan Object, 3)
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s := workspaceLayoutFixture(cx)
		s.setAppearance("dark")
		s.selected = s.sessions[0]
		s.selected["title"] = "Release checks"
		s.selected["status"] = "completed"
		s.api = &delegationFeed{API: s.api, updates: updates}
		s.devices[1]["platform"] = "linux"
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "completed", "items": []Object{
			{"id": "question", "role": "user", "text": "Run the tests and upload the release."},
			{"id": "answer", "role": "assistant", "text": "The test connection dropped. Device Link is off on the Mac."},
		}}}}
		turn := activityTurn{sessionIdentity(s.selected), "fixture"}
		s.deviceCardOpen = map[deviceCardKey]bool{{turn, "remote"}: true, {turn, "mac"}: true}
		s.rebuildMessages()
		s.observeAgentActivity()
		return s.workspaceView(cx)
	}, nsgotest.Size(350, 720), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	cmd := Object{"id": "cmd", "kind": "exec", "target": "remote", "order": 1, "name": "go", "state": "unconfirmed", "parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture"}
	upload := Object{"id": "mac", "kind": "push", "target": "mac", "order": 2, "deviceName": "Release Mac", "platform": "darwin", "name": "release.dmg", "state": "failed", "failure": "denied", "parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture"}
	updates <- Object{"revision": "one", "operations": []Object{upload, cmd}}
	app.WaitFor("id:device-link-toggle-cmd >> text:Result unconfirmed", 3*time.Second)
	app.Find("id:device-link-mac >> text:Device Link is off on the other computer")
	a, b := globalBounds(app.Find("id:device-link-cmd")), globalBounds(app.Find("id:device-link-mac"))
	if b.Origin.Y < a.Origin.Y+a.Size.Height {
		t.Fatalf("out-of-order targets: %v %v", a, b)
	}
	app.Screenshot("device-link-errors")
	updates <- Object{"revision": "one", "heartbeat": true}
	renamed := copyObject(upload)
	renamed["deviceName"] = "Build Mac"
	updates <- Object{"revision": "two", "operations": []Object{cmd, renamed}}
	app.WaitFor("id:device-link-mac >> text:Build Mac", time.Second)
	if !app.Find("id:device-link-toggle-cmd").Props.Expanded || !app.Find("id:device-link-toggle-mac").Props.Expanded {
		t.Fatal("disclosure lost on watch renewal")
	}
}

func TestDeviceLinkLatestOutcome(t *testing.T) {
	l := locales.In("en")
	offline := Object{"state": "failed", "failure": "offline"}
	done := Object{"state": "completed"}
	for _, tc := range []struct {
		ops  []Object
		want string
	}{
		{[]Object{done, done, done, offline, done}, "completed"},
		{[]Object{done, offline}, "failed"},
		{[]Object{offline, offline}, "failed"},
		{[]Object{offline, {"state": "running"}, done}, "running"},
		{[]Object{{"state": "unconfirmed"}, done}, "unconfirmed"},
		{[]Object{offline, {"state": "cancelled"}}, "cancelled"},
	} {
		if got, _ := operationStatus(l, tc.ops); got != tc.want {
			t.Errorf("got %s, want %s", got, tc.want)
		}
	}
}
