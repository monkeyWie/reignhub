//go:build (darwin && !ios) || (linux && !android)

package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/monkeyWie/reignhub/internal/agentcli"
	"github.com/monkeyWie/reignhub/internal/app"
	"github.com/monkeyWie/reignhub/internal/clienthub"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
)

func TestComposerTargetsKeepControllerPairingsLocal(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "rh-composer-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	dir := t.TempDir()
	h, err := clienthub.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	defer closeCLI()
	if err := configureCLI(h, dir, nil); err != nil {
		t.Fatal(err)
	}
	hubs[dir] = h
	defer delete(hubs, dir)
	peer := clienthub.Saved{ID: "https://relay.example|peer", Name: "Office", HasConnected: true, Key: "private-key"}
	if err := h.DB.SaveEnvironment(peer.ID, peer); err != nil {
		t.Fatal(err)
	}
	read := func(target string) string {
		raw, err := json.Marshal(map[string]any{
			"method": "client.call", "dataDir": dir, "target": target,
			"request": control.Request{Method: "composer.targets", Fresh: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		return CallContext(t.Context(), string(raw))
	}
	if got := read(control.LocalTarget); strings.Contains(got, peer.Name) || strings.Contains(got, `"error"`) || strings.Contains(got, peer.Key) {
		t.Fatal("disconnected device leaked into local composer or lookup failed")
	}
	if got := read(peer.ID); !strings.Contains(got, `"error"`) || strings.Contains(got, peer.Name) {
		t.Fatal("remote composer fell back to controller pairings")
	}
}

func TestDelegationDefaultAndPersistentOptOut(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "rh-home-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	dir := t.TempDir()
	h, err := clienthub.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	defer closeCLI()
	check := func(choice *bool, want bool) {
		t.Helper()
		if err := configureCLI(h, dir, choice); err != nil || cliServers[h] == nil || swarmEnabled[h] != want {
			t.Fatal("configure", want, err)
		}
	}
	check(nil, true)
	skill := func(base string) string { return filepath.Join(home, base, "skills", "reignhub", "SKILL.md") }
	exe, _ := os.Executable()
	for _, base := range []string{".agents", ".claude"} {
		b, err := os.ReadFile(skill(base))
		if err != nil || !bytes.Contains(b, []byte(exe)) || !bytes.Contains(b, []byte("agent wait TASK")) {
			t.Fatal("skill not installed")
		}
	}
	source := skill(".reignhub")
	for _, base := range []string{".agents", ".claude"} {
		target, err := os.Readlink(filepath.Dir(skill(base)))
		if err != nil || target != filepath.Dir(source) {
			t.Fatal("missing shared Skill link", base, err)
		}
	}
	closeCLI()
	if _, err := os.Lstat(filepath.Dir(skill(".claude"))); !os.IsNotExist(err) {
		t.Fatal("entry survived quit")
	}
	check(nil, true)
	off, on := false, true
	check(&off, false)
	check(nil, false)
	if _, err := os.Stat(skill(".claude")); err != nil {
		t.Fatal("outgoing Device Link lost the shared Skill")
	}
	closeCLI()
	if err = os.Mkdir(filepath.Dir(skill(".claude")), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(skill(".claude"), []byte("my skill"), 0600); err != nil {
		t.Fatal(err)
	}
	check(&on, true)
	if cliIssues[h] != "skill" {
		t.Fatal("missing conflict feedback")
	}
	check(nil, true)
	check(&off, false)
	if b, err := os.ReadFile(skill(".claude")); err != nil || string(b) != "my skill" {
		t.Fatal("user skill overwritten")
	}
}

type skillProbe struct {
	provider.Provider
	skill string
}

func (*skillProbe) Status(context.Context) provider.Status {
	return provider.Status{ID: "codex-app", Name: "Codex", State: "ready", Capabilities: provider.Capabilities{Send: true, Steer: true, Create: true}}
}
func (p *skillProbe) Send(ctx context.Context, session, text string) error {
	p.skill = delegation.Skill(ctx)
	return nil
}

func (p *skillProbe) Steer(ctx context.Context, session, turn, text string) error {
	return p.Send(ctx, session, text)
}

func skillFixture(t *testing.T) (*clienthub.Hub, string, *control.Dispatcher, *skillProbe) {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "rh-skill-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	dir := t.TempDir()
	h, err := clienthub.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close() })
	probe := &skillProbe{}
	d := &control.Dispatcher{Providers: map[string]provider.Provider{"codex-app": probe}}
	hosts[dir] = &app.Embedded{Dispatcher: d}
	t.Cleanup(func() { delete(hosts, dir) })
	t.Cleanup(closeCLI)
	h.SetLocal(hosts[dir], "desktop")
	if err := configureCLI(h, dir, nil); err != nil {
		t.Fatal(err)
	}
	return h, dir, d, probe
}

func TestCodexDelegationSkillSelection(t *testing.T) {
	_, _, d, probe := skillFixture(t)
	want, err := filepath.EvalSymlinks(filepath.Join(os.Getenv("HOME"), ".agents", "skills", "reignhub", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	agent := control.ComposerTarget{Device: control.LocalTarget, Agent: "new-agent", Name: "Reviewer"}
	for _, call := range []func(context.Context, control.Request) control.Response{d.HandleRequest, d.HandleRemote} {
		for _, method := range []string{"send", "steer"} {
			r := control.Request{Provider: "codex-app", Method: method, Session: "parent", Text: "#Reviewer", Targets: []control.ComposerTarget{agent}}
			if got := call(t.Context(), r); got.Error != "" || probe.skill != want {
				t.Fatal("missing host Skill for selected Agent", method, got.Error)
			}
			r.Targets = nil
			for _, text := range []string{
				"#Reviewer", "#Reviewer (Agent Swarm, agent=\"new-agent\", device=\"local\")",
				"用 Agent 协同检查这次改动", "先让 Claude Code 设计，再让 Codex 实现", "让 Windows 电脑帮我复现一下",
				"用设备互联传一下文件", "把最新安装包传到另一台 Mac", "Copy this file to my other Mac",
				"Use Agent Swarm to review", "不要调用本机 ZCode", "如何在另一台电脑上安装", "普通消息",
			} {
				r.Text = text
				if got := call(t.Context(), r); got.Error != "" || probe.skill != "" {
					t.Fatal("plain text selected a Skill", method, text, got.Error)
				}
			}
			r.Targets, r.Delegated = []control.ComposerTarget{agent}, true
			if got := call(t.Context(), r); got.Error != "" || probe.skill != "" {
				t.Fatal("delegated prompt selected a Skill", method, got.Error)
			}
			r.Delegated, r.Targets[0].Offline = false, true
			if got := call(t.Context(), r); got.Error == "" {
				t.Fatal("accepted an offline target")
			}
		}
	}
	if err := os.WriteFile(want, []byte("manually edited"), 0600); err != nil {
		t.Fatal(err)
	}
	r := control.Request{Provider: "codex-app", Method: "send", Session: "parent", Text: "#Reviewer", Targets: []control.ComposerTarget{agent}}
	if got := d.HandleRequest(t.Context(), r); got.Error != "" || probe.skill != "" {
		t.Fatal("selected modified Skill", got.Error)
	}
}

func TestIndependentDirectAndDelegationSettings(t *testing.T) {
	h, dir, d, probe := skillFixture(t)
	selected := func(paired bool, targets ...control.ComposerTarget) bool {
		t.Helper()
		call := d.HandleRequest
		if paired {
			call = d.HandleRemote
		}
		r := control.Request{Provider: "codex-app", Method: "send", Session: "parent", Text: "帮我看看", Targets: targets}
		if got := call(t.Context(), r); got.Error != "" {
			t.Fatal(got.Error)
		}
		return probe.skill != ""
	}
	agent := control.ComposerTarget{Device: control.LocalTarget, Agent: "example"}
	device := control.ComposerTarget{Device: "https://relay.example|peer"}
	remoteAgent := control.ComposerTarget{Device: device.Device, Agent: agent.Agent}
	if !selected(false, agent) || !selected(false, device) || !selected(false, remoteAgent) ||
		selected(false, control.ComposerTarget{Device: control.LocalTarget}) ||
		!selected(true, device) || !selected(true, remoteAgent) {
		t.Fatal("selected a Skill outside the composer's target scope")
	}
	server := cliServers[h]
	off := false
	if err := configureCLI(h, dir, &off); err != nil || server != cliServers[h] {
		t.Fatal("changing Agent Swarm interrupted Device Link", err)
	}
	if selected(false, agent) || selected(true, agent) || selected(false, remoteAgent) || selected(true, remoteAgent) || !selected(true, device) || !selected(false, device) || !selected(false, agent, device) {
		t.Fatal("Agent Swarm opt-out and Device Link must remain independent")
	}
	closeCLI()
	if selected(false, device) {
		t.Fatal("selected a Skill after shutdown")
	}
	if err := configureCLI(h, dir, nil); err != nil || swarmEnabled[h] {
		t.Fatal("unexpected Swarm state", err)
	}
	if !selected(false, device) || selected(false, agent) || selected(false) {
		t.Fatal("wrong Skill selection after restart")
	}
}

func TestDesktopProfileManagementAndPairedDiscovery(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "rh-profiles-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("HOME", home)
	dir := t.TempDir()
	h, err := clienthub.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	d := &control.Dispatcher{}
	hosts[dir] = &app.Embedded{Dispatcher: d}
	hubs[dir] = h
	defer delete(hosts, dir)
	defer delete(hubs, dir)
	defer closeCLI()
	if err := configureCLI(h, dir, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"windows", "unrelated"} {
		peer := clienthub.Saved{ID: "https://relay.example|" + name, Name: name, HasConnected: true, Key: "private-key"}
		if err := h.DB.SaveEnvironment(peer.ID, peer); err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	call := func(method string, p any, out any) {
		t.Helper()
		request, err := json.Marshal(map[string]any{"method": method, "dataDir": dir, "params": p})
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Result json.RawMessage
			Error  string
		}
		if err := json.Unmarshal([]byte(CallContext(ctx, string(request))), &response); err != nil || response.Error != "" {
			t.Fatalf("%s: %v %s", method, err, response.Error)
		}
		if out != nil {
			if err := json.Unmarshal(response.Result, out); err != nil {
				t.Fatal(err)
			}
		}
	}
	read := func() []control.ComposerTarget {
		t.Helper()
		r := d.HandleRemote(ctx, control.Request{Method: "composer.targets"})
		var items []control.ComposerTarget
		if r.Error != "" || json.Unmarshal(r.Result, &items) != nil {
			t.Fatal("paired discovery failed", r.Error)
		}
		for _, secret := range []string{"unrelated", "private-key", "private instructions"} {
			if bytes.Contains(r.Result, []byte(secret)) {
				t.Fatal("leaked private data")
			}
		}
		return items
	}
	p := swarm.Profile{Name: "Windows QA", Device: "https://relay.example|windows", DeviceName: "Windows", Agent: "test", Role: "private instructions"}
	call("host.delegation.profile.save", p, &p)
	list := read()
	if len(list) != 1 || !list[0].Offline || list[0].Profile != p.Ref() {
		t.Fatal("missing offline profile")
	}
	off := false
	if err := configureCLI(h, dir, &off); err != nil {
		t.Fatal(err)
	}
	if len(read()) != 0 {
		t.Fatal("disabled swarm exposed profiles")
	}
	var saved []swarm.Profile
	call("host.delegation.profiles", nil, &saved)
	if len(saved) != 1 || saved[0].Role != p.Role {
		t.Fatal("definition lost on disable")
	}
	on := true
	if err := configureCLI(h, dir, &on); err != nil {
		t.Fatal(err)
	}
	p.Name = "Release tests"
	call("host.delegation.profile.save", p, &p)
	if list := read(); len(list) != 1 || list[0].Name != p.Name || list[0].Profile == saved[0].Ref() {
		t.Fatal("stale projection")
	}
	call("host.delegation.profile.delete", p, nil)
	if len(read()) != 0 {
		t.Fatal("removed profile remained available")
	}
}

func TestPairedProfileUsesOnlyHostManagedSkill(t *testing.T) {
	h, _, d, probe := skillFixture(t)
	p, err := swarm.Save(t.Context(), h.DB.DB, swarm.Profile{Name: "Reviewer", Device: "local", Agent: "codex-app", Role: "private"})
	if err != nil {
		t.Fatal(err)
	}
	r := control.Request{ID: "from-phone", Method: "send", Provider: "codex-app", Session: "parent", Text: "Review", Targets: []control.ComposerTarget{control.ProfileTarget(p)}}
	if got := d.HandleRemote(t.Context(), r); got.Error != "" || probe.skill == "" || probe.skill != agentcli.InstalledSkill() {
		t.Fatal("remote profile lost the managed Skill", got.Error)
	}
	r.Targets[0].Agent = "modified"
	if got := d.HandleRemote(t.Context(), r); got.Error == "" {
		t.Fatal("accepted altered profile")
	}
	r.Targets = nil
	if got := d.HandleRemote(t.Context(), r); got.Error != "" || probe.skill != "" {
		t.Fatal("ordinary remote send reused the Skill", got.Error)
	}
	// A published profile can point to a second desktop without exposing
	// that desktop as a separately selectable device on the phone.
	p.Device = "https://relay.example|windows"
	d.SetProfileTargets(func(context.Context) ([]control.ComposerTarget, error) {
		return []control.ComposerTarget{control.ProfileTarget(p)}, nil
	})
	r.Method, r.Targets = "steer", []control.ComposerTarget{control.ProfileTarget(p)}
	if got := d.HandleRemote(t.Context(), r); got.Error != "" || probe.skill == "" || probe.skill != agentcli.InstalledSkill() {
		t.Fatal("paired steer lost the published cross-device profile", got.Error)
	}
}
