package hubui

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/swarm"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type profileSettingsFixture struct {
	API
	mu       sync.Mutex
	list     []swarm.Profile
	failRead bool
}

func (f *profileSettingsFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	f.mu.Lock()
	switch method {
	case "host.delegation.enabled":
		f.mu.Unlock()
		return nil, nil
	case "host.delegation.profiles":
		defer f.mu.Unlock()
		if f.failRead {
			f.failRead = false
			return nil, fmt.Errorf("读取预设失败")
		}
		return slices.Clone(f.list), nil
	case "host.delegation.profile.save":
		defer f.mu.Unlock()
		next, err := profileResult[swarm.Profile](p, nil)
		if err != nil {
			return nil, err
		}
		for i, v := range f.list {
			if v.ID == next.ID {
				if v.Revision != next.Revision {
					return nil, swarm.ErrStale
				}
				next.Revision += "n"
				f.list[i] = next
				return next, nil
			}
			if v.Name == next.Name {
				return nil, swarm.ErrConflict
			}
		}
		if next.ID != "" || next.Revision != "" {
			return nil, swarm.ErrInvalid
		}
		next.ID, next.Revision = fmt.Sprint(len(f.list)+1), "v"
		f.list = append(f.list, next)
		return next, nil
	case "host.delegation.profile.delete":
		defer f.mu.Unlock()
		f.list = slices.DeleteFunc(f.list, func(v swarm.Profile) bool { return v.ID == str(p, "id") && v.Revision == str(p, "revision") })
		return nil, nil
	case "client.call":
		switch str(r, "method") {
		case "composer.targets":
			defer f.mu.Unlock()
			return []Object{{"device": "local", "agent": "codex-app", "name": "Codex"}, {"device": "peer", "agent": "claude-code", "name": "Claude Code", "label": "Windows Studio"}, {"device": "peer", "label": "Windows Studio"}}, nil
		case "models":
			defer f.mu.Unlock()
			if target == "local" {
				effort := &provider.ComposerControl{ID: "effort"}
				for _, id := range []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"} {
					effort.Choices = append(effort.Choices, provider.ComposerChoice{ID: id, Label: id})
				}
				provider.NormalizeEffortControl(effort)
				return []provider.Model{{ID: "local-model", Name: "Codex", Default: true, Effort: effort}}, nil
			}
			return []provider.Model{{ID: target + "-model", Name: "Sonnet 4.6", Effort: &provider.ComposerControl{Choices: []provider.ComposerChoice{{ID: "low"}, {ID: "high"}}}}}, nil
		}
	}
	f.mu.Unlock()
	return f.API.Call(ctx, method, p, target, r)
}

func openProfileSettingsFixture(t *testing.T, width, height core.Points, theme string, f *profileSettingsFixture) *nsgotest.App {
	t.Helper()
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		f.API = newDemoAPI()
		s := newState(cx, f)
		s.applyColors()
		s.setAppearance(theme)
		s.host = Object{"delegationEnabled": true}
		s.width.Set(width)
		return s.preferences(cx, "swarm")
	}, nsgotest.Size(width, height), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN"}))
	app.WaitFor("id:swarm-settings", 2*time.Second)
	return app
}

func TestSwarmProfileSettings(t *testing.T) {
	f := &profileSettingsFixture{failRead: true}
	app := openProfileSettingsFixture(t, 1120, 820, "light", f)
	app.WaitFor("id:profiles-retry", time.Second)
	app.Press("id:profiles-retry")
	app.WaitForGone("id:profiles-retry", time.Second)
	app.WaitFor("id:add-profile", time.Second)
	scroll := app.Find("id:settings-scroll").ID
	app.Press("id:add-profile")
	app.WaitFor("id:dialog-profile-editor >> text:Codex", time.Second)
	app.Type("id:profile-name", "Windows 测试")
	app.Type("id:profile-role", "在 Windows 上复现问题，保留失败的命令和错误摘要。")
	selectOption := func(field string, index int) {
		t.Helper()
		app.Press("id:profile-" + field)
		item := fmt.Sprintf("id:profile-%s-%d", field, index)
		app.WaitFor(item, time.Second)
		app.Press(item)
		app.WaitForGone(item, time.Second)
	}
	selectOption("device", 1)
	app.WaitFor("id:dialog-profile-editor >> text:Claude Code", time.Second)
	app.WaitForGone("id:profile-models-loading", time.Second)
	selectOption("model", 1)
	selectOption("effort", 2)
	app.Press("id:profile-save")
	app.WaitFor("id:profile-row-1", time.Second)
	f.mu.Lock()
	p := f.list[0]
	f.mu.Unlock()
	if p.Device != "peer" || p.Agent != "claude-code" || p.Model != "peer-model" || p.Effort != "high" || p.Role == "" {
		t.Fatal("lost settings", p)
	}
	app.Press("id:profile-row-1")
	app.WaitFor("id:profile-name", time.Second)
	app.Clear("id:profile-name")
	app.Type("id:profile-name", "Windows 验证")
	app.WaitForGone("id:profile-targets-loading", time.Second)
	app.WaitForGone("id:profile-models-loading", time.Second)
	app.Press("id:profile-save")
	app.WaitFor("text:Windows 验证", time.Second)
	app.Press("id:profile-more-1")
	app.Press("id:profile-copy-1")
	app.WaitFor("id:profile-name", time.Second)
	if app.Find("id:profile-role").Text != p.Role {
		t.Fatal("duplicate lost role")
	}
	app.Clear("id:profile-name")
	app.Type("id:profile-name", "Windows 验证")
	app.WaitForGone("id:profile-targets-loading", time.Second)
	app.WaitForGone("id:profile-models-loading", time.Second)
	app.Press("id:profile-save")
	app.WaitFor("text:预设名称已存在", time.Second)
	app.Clear("id:profile-name")
	app.Type("id:profile-name", "验证副本")
	app.Press("id:profile-save")
	app.WaitFor("id:profile-row-2", time.Second)
	for _, action := range []string{"cancel", "confirm"} {
		app.Press("id:profile-more-2")
		app.Press("id:profile-delete-2")
		app.WaitFor("id:dialog-profile-delete", time.Second)
		app.Press("id:profile-delete-" + action)
		app.WaitForGone("id:dialog-profile-delete", time.Second)
	}
	app.WaitForGone("id:profile-row-2", time.Second)
	if !app.Exists("id:profile-row-1") || app.Find("id:settings-scroll").ID != scroll {
		t.Fatal("settings page or original profile was lost")
	}
	if app.Exists("id:swarm-diagram") {
		t.Fatal("example remained after creation")
	}
	app.Press("id:profile-more-1")
	app.Press("id:profile-delete-1")
	app.Press("id:profile-delete-confirm")
	app.WaitFor("id:swarm-diagram", time.Second)
	app.Press("id:delegation-enabled")
	app.WaitFor("text:开启协同后即可使用预设", time.Second)
	app.WaitForGone("id:add-profile", time.Second)
	app.Press("id:delegation-enabled")
	app.WaitFor("id:add-profile", time.Second)
}

func TestSwarmProfileEffort(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			f := &profileSettingsFixture{}
			app := openProfileSettingsFixture(t, 1100, 850, theme, f)
			app.WaitFor("id:add-profile", time.Second)
			app.Press("id:add-profile")
			app.WaitFor("id:dialog-profile-editor >> text:Codex", time.Second)
			app.Type("id:profile-name", "代码审查")
			app.WaitForGone("id:profile-models-loading", time.Second)
			app.Press("id:profile-effort")
			for i, label := range []string{"极高", "最高", "极致", "持续执行"} {
				app.WaitFor(fmt.Sprintf("id:profile-effort-%d >> text:%s", i+4, label), time.Second)
			}
			app.Advance(300 * time.Millisecond)
			app.Screenshot("profile-effort-" + theme)
			app.Press("id:profile-effort-6")
			app.WaitForGone("id:profile-effort-6", time.Second)
			app.Press("id:profile-save")
			app.WaitFor("id:profile-row-1", time.Second)
			f.mu.Lock()
			defer f.mu.Unlock()
			if got := f.list[0].Effort; got != "ultra" {
				t.Fatalf("selected Ultra but saved %q", got)
			}
		})
	}
}

func TestSwarmProfilePresentation(t *testing.T) {
	for _, tc := range []struct {
		width, height core.Points
		theme         string
	}{{1100, 780, "light"}, {1100, 780, "dark"}, {360, 600, "dark"}, {360, 600, "light"}} {
		id := fmt.Sprintf("%s-%d", tc.theme, int(tc.width))
		t.Run(id, func(t *testing.T) {
			f := &profileSettingsFixture{list: []swarm.Profile{
				{ID: "one", Name: "安全审查", Device: "local", Agent: "codex-app", AgentName: "Codex", Role: "检查数据权限和并发操作的边界。"},
				{ID: "two", Name: "Windows 跨平台构建与回归测试", Device: "peer", DeviceName: "Windows Studio", Agent: "claude-code", AgentName: "Claude Code", Model: "peer-model", ModelName: "Sonnet 4.6", Effort: "high", Role: "在 Windows 上复现问题，保留失败的命令和错误摘要。"},
			}}
			app := openProfileSettingsFixture(t, tc.width, tc.height, tc.theme, f)
			app.WaitFor("id:profile-row-two", 2*time.Second)
			app.Advance(300 * time.Millisecond)
			app.Screenshot("profiles-" + id)
			activateTestControl(app, "profile-row-two")
			app.WaitFor("id:profile-name", 2*time.Second)
			app.WaitForGone("id:profile-targets-loading", time.Second)
			app.WaitForGone("id:profile-models-loading", time.Second)
			app.Advance(350 * time.Millisecond)
			app.Screenshot("profile-form-" + id)
			for _, key := range []string{"profile-name", "profile-device", "profile-agent", "profile-model", "profile-effort", "profile-role", "profile-save"} {
				b := globalBounds(app.Find("id:" + key))
				if b.Origin.X < 0 || b.Origin.X+b.Size.Width > tc.width+1 || b.Size.Width < 40 {
					t.Fatal("field clipped", key, b)
				}
				if (key == "profile-save" || key == "profile-role") && b.Origin.Y+b.Size.Height > tc.height+1 {
					t.Fatal("cannot reach save", b)
				}
			}
			activateTestControl(app, "profile-cancel")
			app.WaitForGone("id:dialog-profile-editor", time.Second)
		})
	}
}

func TestSwarmEmpty(t *testing.T) {
	for _, tc := range []struct {
		width, height core.Points
		theme         string
	}{{1100, 780, "dark"}, {1100, 780, "light"}, {320, 568, "dark"}, {360, 600, "light"}, {760, 640, "light"}} {
		id := fmt.Sprintf("%s-%d", tc.theme, int(tc.width))
		t.Run(id, func(t *testing.T) {
			app := openProfileSettingsFixture(t, tc.width, tc.height, tc.theme, &profileSettingsFixture{})
			app.WaitFor("id:swarm-diagram", 2*time.Second)
			app.Advance(300 * time.Millisecond)
			app.Screenshot("swarm-empty-" + id)
			bounds := func(id string) core.Bounds { return globalBounds(app.Find("id:" + id)) }
			a, b, c, d := bounds("swarm-start"), bounds("swarm-review"), bounds("swarm-test"), bounds("swarm-end")
			area := bounds("settings-scroll")
			for _, node := range []core.Bounds{a, b, c, d, bounds("add-profile")} {
				if node.Origin.X < area.Origin.X || node.Origin.X+node.Size.Width > area.Origin.X+area.Size.Width+1 || node.Origin.Y+node.Size.Height > area.Origin.Y+area.Size.Height+1 {
					t.Fatal("clipped empty state", area, node)
				}
			}
			if tc.width == 1100 {
				if !(a.Origin.X < b.Origin.X && b.Origin.X == c.Origin.X && c.Origin.X < d.Origin.X) {
					t.Fatal("expected horizontal flow", a, b, c, d)
				}
			} else if !(a.Origin.Y < b.Origin.Y && b.Origin.Y == c.Origin.Y && c.Origin.Y < d.Origin.Y) {
				t.Fatal("expected vertical flow", a, b, c, d)
			}
			if app.Exists("text:协同权限") {
				t.Fatal("unexpected permanent explanation")
			}
			activateTestControl(app, "swarm-help")
			app.WaitFor("text:协同权限", time.Second)
		})
	}
}
