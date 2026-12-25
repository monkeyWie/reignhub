package hubui

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestWorkflowLayout(t *testing.T) {
	nodes := []workflowNode{
		{node: "release", deps: [4]string{"test", "security", "plan"}},
		{node: "plan"},
		{node: "test", deps: [4]string{"edit"}},
		{node: "security", deps: [4]string{"edit", "plan"}},
		{node: "edit", deps: [4]string{"plan"}},
	}
	for _, w := range []core.Points{288, 540, 860} {
		g := layoutWorkflow(nodes, w)
		if len(g.positions) != 5 || len(g.edges) != 7 || g.vertical != (w < 530) {
			t.Fatal("missing dependencies", g)
		}
		for _, e := range g.edges {
			for j := 1; j < len(e.points); j++ {
				a, b := e.points[j-1], e.points[j]
				if a.X != b.X && a.Y != b.Y {
					t.Fatal("non-orthogonal dependency", e)
				}
				for i, p := range g.positions {
					if max(a.X, b.X) > p.X && min(a.X, b.X) < p.X+g.card.Width && max(a.Y, b.Y) > p.Y && min(a.Y, b.Y) < p.Y+g.card.Height {
						t.Fatal("connector traversed a card", e, i)
					}
				}
			}
		}
	}
	for _, bad := range []workflowNode{{node: "plan"}, {node: "other", deps: [4]string{"missing"}}, {node: "loop", deps: [4]string{"loop"}}} {
		if g := layoutWorkflow(append(nodes, bad), 600); len(g.edges) > 0 {
			t.Fatal("rendered invalid dependency")
		}
	}
}

func workflowFixtureLinks() []Object {
	var links []Object
	add := func(key, title, state, agent, device, session string, deps ...string) {
		links = append(links, Object{"id": "id-" + key, "workflow": "release", "node": key, "title": title, "order": len(links), "dependsOn": deps,
			"parentAgent": "codex-app", "parentSession": "build", "parentTurn": "fixture", "agent": agent, "target": device, "session": session, "state": state})
	}
	add("plan", "制定验证方案", "completed", "codex-app", "local", "plan-child")
	add("review", "审查代码", "inProgress", "claude-code", "remote", "review", "plan")
	add("test", "运行集成测试", "needsApproval", "zcode", "remote", "test-child", "plan")
	add("report", "汇总报告", "queued", "codex-app", "local", "", "review", "test")
	links[2]["dependsOn"] = []any{"plan"}
	links[2]["profileName"] = "回归测试"
	links[1]["modelName"] = "Sonnet 4.6"
	links[1]["effort"] = "high"
	return links
}

func TestWorkflowLight(t *testing.T) { checkWorkflow(t, "light", false) }
func TestWorkflowDark(t *testing.T)  { checkWorkflow(t, "dark", false) }
func TestWorkflowPhone(t *testing.T) { checkWorkflow(t, "dark", true) }

func checkWorkflow(t *testing.T, theme string, phone bool) {
	t.Helper()
	env := core.Environment{OS: core.OSMacOS, Locale: "zh-CN", Idiom: core.IdiomDesktop}
	width, height := core.Points(1120), core.Points(760)
	if phone {
		env.OS = core.OSAndroid
		env.Idiom = core.IdiomPhone
		width, height = 320, 700
	}
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = workspaceLayoutFixture(cx)
		s.setAppearance(theme)
		s.selected = s.sessions[0]
		s.setDelegationLinks(workflowFixtureLinks())
		s.transcript = Object{"turns": []Object{{"id": "fixture", "status": "completed", "items": []Object{{"id": "question", "role": "user", "text": "检查这次同步逻辑的变更，测试后给我一份报告。"}, {"id": "answer", "role": "assistant", "text": "验证方案已就绪，代码审查和集成测试正在并行推进。"}}}}}
		s.rebuildMessages()
		return s.workspaceView(cx)
	}, nsgotest.Size(width, height), nsgotest.Environment(env))
	const toggle = "delegation-toggle-release"
	const panel = "id:delegation-group-release"
	app.WaitFor("id:"+toggle, 2*time.Second)
	app.Advance(300 * time.Millisecond)
	statusGap := func() core.Points {
		h := globalBounds(app.Find("id:" + toggle))
		b := globalBounds(app.Find("id:workflow-result"))
		return h.Origin.X + h.Size.Width - b.Origin.X - b.Size.Width
	}
	approvalX := statusGap()
	app.Find("id:" + toggle + " >> text:1/4")
	if !strings.Contains(app.Find("id:"+toggle).Props.Label, "等待审批") {
		t.Fatal("approval missing")
	}
	header := globalBounds(app.Find("id:" + toggle))
	folded := globalBounds(app.Find(panel))
	title := globalBounds(app.Find("id:" + toggle + " >> text:协同任务"))
	progress := globalBounds(app.Find("id:" + toggle + " >> id:workflow-agents"))
	if folded.Size.Height != activityCardHeight || title.Origin.Y+title.Size.Height > progress.Origin.Y || title.Origin.X != progress.Origin.X {
		t.Fatalf("workflow header %v, title %v, progress %v", header, title, progress)
	}
	if app.Exists("id:delegation-id-test") {
		t.Fatal("workflow must begin collapsed")
	}
	id := fmt.Sprintf("%s-%d", theme, int(width))
	app.Screenshot("workflow-folded-" + id)
	app.Press("id:" + toggle)
	app.WaitFor("id:delegation-id-report", 2*time.Second)
	app.Advance(300 * time.Millisecond)
	expanded := globalBounds(app.Find(panel))
	button := app.Find(panel + " >> id:" + toggle)
	top := globalBounds(button)
	graph := globalBounds(app.Find(panel + " >> id:workflow-graph-release"))
	if x := statusGap(); x != approvalX {
		t.Fatalf("expanding the workflow moved its status from %v to %v", approvalX, x)
	}
	if !button.Props.Expanded || top.Size.Height != header.Size.Height || expanded.Size.Width != globalBounds(app.Find("id:delegation-bar-fixture")).Size.Width ||
		top.Origin.X != expanded.Origin.X+1 || top.Size.Width != expanded.Size.Width-2 ||
		graph.Origin.Y <= top.Origin.Y+top.Size.Height || graph.Origin.Y+graph.Size.Height >= expanded.Origin.Y+expanded.Size.Height ||
		graph.Origin.X <= expanded.Origin.X || graph.Origin.X+graph.Size.Width >= expanded.Origin.X+expanded.Size.Width {
		t.Fatalf("workflow should share one frame: panel %v header %v graph %v", expanded, top, graph)
	}
	app.Screenshot("workflow-expanded-" + id)
	if app.Find("id:delegation-id-report").Props.Role == core.RoleButton {
		t.Fatal("missing child is clickable")
	}
	bounds := func(key string) core.Bounds { return globalBounds(app.Find("id:delegation-id-" + key)) }
	a, b, c, d := bounds("plan"), bounds("review"), bounds("test"), bounds("report")
	for _, r := range []core.Bounds{a, b, c, d} {
		if r.Origin.X < 0 || r.Origin.X+r.Size.Width > width+1 {
			t.Fatal("clipped diagram", r, width)
		}
	}
	if phone {
		if !(a.Origin.Y < b.Origin.Y && b.Origin.Y == c.Origin.Y && c.Origin.Y < d.Origin.Y && b.Origin.X < c.Origin.X) {
			t.Fatal("expected vertical layers", a, b, c, d)
		}
	} else if !(a.Origin.X < b.Origin.X && b.Origin.X == c.Origin.X && c.Origin.X < d.Origin.X && b.Origin.Y < c.Origin.Y) {
		t.Fatal("expected horizontal layers", a, b, c, d)
	}
	viewport := app.Find("id:workflow-graph-release").ID
	app.Post(func() {
		links := workflowFixtureLinks()
		links[2]["state"] = "failed"
		links[3]["state"] = "blocked"
		slices.Reverse(links)
		s.setDelegationLinks(links)
		s.rebuildMessages()
		s.changed()
	})
	app.WaitUntil(time.Second, func() bool { return strings.Contains(app.Find("id:delegation-id-report").Props.Label, "已阻止") })
	if app.Find("id:workflow-graph-release").ID != viewport || bounds("plan") != a {
		t.Fatal("state change moved graph")
	}
	if x := statusGap(); x != approvalX {
		t.Fatalf("updating the workflow moved its status from %v to %v", approvalX, x)
	}
	app.Screenshot("workflow-failed-" + id)
	activateTestControl(app, "delegation-id-review")
	app.WaitFor("id:delegation-id-review >> text:返回主会话", 2*time.Second)
	activateTestControl(app, "delegation-id-review")
	app.WaitFor("id:workflow-graph-release", 2*time.Second)
	activateTestControl(app, toggle)
	app.WaitForGone("id:workflow-graph-release", time.Second)
	if collapsed := globalBounds(app.Find(panel)); collapsed.Size.Height != folded.Size.Height || collapsed.Size.Width >= expanded.Size.Width || app.Find("id:"+toggle).Props.Expanded {
		t.Fatalf("workflow did not collapse to a compact card: %v", collapsed)
	}
}

func TestWorkflowAgentOrder(t *testing.T) {
	cards := []delegationCard{
		{agent: "zcode", workflowNode: workflowNode{node: "last", deps: [4]string{"middle"}}},
		{agent: "codex-app", workflowNode: workflowNode{node: "first"}},
		{agent: "antigravity", workflowNode: workflowNode{node: "middle", deps: [4]string{"first"}}},
		{agent: "codex-app", workflowNode: workflowNode{node: "another", deps: [4]string{"first"}}},
	}
	if agents := workflowAgents(cards); !slices.Equal(agents, []string{"codex-app", "antigravity", "zcode"}) {
		t.Fatal(agents)
	}
}
