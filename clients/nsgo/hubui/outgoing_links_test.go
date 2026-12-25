package hubui

import (
	"fmt"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/pkg/persistence"
	"github.com/nsgo-dev/nsgo/core"
)

func TestOutgoingLinkReconciliationPreservesRealUploads(t *testing.T) {
	const body = "Review [one](src/one.go) and ![example](chart.png)"
	sent := &outgoingMessage{Text: body, Attachments: []Object{{"sha256": "uploaded"}}, Timestamp: 1_800_000_000_000}
	echo := Message{Role: "user", ID: "t|m", Text: body + "\n", Timestamp: sent.Timestamp + 93, Attachments: []Object{
		{"kind": "file", "source": "src/one.go", "sha256": "linked"},
		{"kind": "image", "inline": true, "source": "chart.png"},
		{"kind": "image", "source": "/inputs/photo.png", "sha256": "other"},
	}}
	if matchesOutgoing(sent, echo) {
		t.Fatal("accepted a different upload")
	}
	echo.Attachments[2]["sha256"] = "uploaded"
	if !matchesInitialEcho(sent, echo) {
		t.Fatal("linked files prevented confirmation")
	}
	sent.Known = map[string]bool{echo.ID: true}
	if matchesInitialEcho(sent, echo) {
		t.Fatal("accepted a known identical message")
	}
	delete(sent.Known, echo.ID)
	echo.Timestamp -= 3600_000
	if matchesInitialEcho(sent, echo) {
		t.Fatal("accepted an unrelated old message")
	}
}

type echoFixture struct {
	*demoAPI
	persistence.HistoryDAO
	persistence.NavigationDAO
}

func TestOutgoingInitialLinkClearsOnOfflineReopen(t *testing.T) {
	for _, n := range []int{2, persistence.WindowSize + 5, persistence.WindowSize + 6} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			dao := timelineTestDAO(t)
			key := persistence.Session{Env: "local", Provider: "codex-app", ID: fmt.Sprintf("echo-%d", n)}
			const prompt = "Review [a](a.go), [b](b.go), [c](c.go), [d](d.md)"
			const sentAt = int64(1_800_000_000_000)
			cached := outgoingTranscript(Object{"id": "initial", "role": "user", "text": prompt + "\n", "timestampMs": sentAt + 93, "attachments": []Object{
				{"source": "a.go"}, {"source": "b.go"}, {"source": "c.go"}, {"source": "d.md"},
			}})
			turns := objects(cached["turns"])
			for i := 1; i < n; i++ {
				turns = append(turns, Object{"id": fmt.Sprintf("turn%d", i), "status": "completed", "items": []Object{{"id": "answer", "role": "assistant", "text": "next"}}})
			}
			cached["turns"] = turns
			cached["localMessages"] = []Object{{"id": "stale", "text": prompt, "status": "accepted", "timestamp": sentAt, "known": Object{"later|prompt": true}}}
			if err := dao.ApplyHistory(t.Context(), key, persistence.Diff("", nil, cached)); err != nil {
				t.Fatal(err)
			}
			tail, err := dao.ReadPage(t.Context(), key, openingPageQuery())
			if err != nil {
				t.Fatal(err)
			}
			if (tail.Before != nil) != (n > persistence.WindowSize) {
				t.Fatal("wrong opening page")
			}
			api := &echoFixture{newDemoAPI(), dao, dao.(persistence.NavigationDAO)}
			var s *State
			app := startRenderedView(t, func(cx *core.Scope) core.Node {
				s = newState(cx, api)
				s.target, s.selected = key.Env, Object{"providerId": key.Provider, "id": key.ID}
				s.transcript = tail.View()
				s.restoreOutgoing(s.transcript)
				if n == persistence.WindowSize+6 {
					// Leave and return before the first lookup posts its result.
					m := s.outgoing[s.key()][0]
					s.sessionGeneration++
					s.selected = Object{"providerId": key.Provider, "id": "elsewhere"}
					s.restoreOutgoing(nil)
					s.sessionGeneration++
					s.selected = Object{"providerId": key.Provider, "id": key.ID}
					s.restoreOutgoing(s.transcript)
					if s.outgoing[s.key()][0] != m {
						t.Error("replaced the in-memory delivery on return")
					}
				}
				s.reconcileOutgoing(time.Time{})
				s.rebuildMessages()
				return core.View{Style: fill}
			})
			app.WaitUntil(3*time.Second, func() bool {
				p, e := dao.ReadPage(t.Context(), key, persistence.PageQuery{})
				return e == nil && len(objects(p.Transcript["localMessages"])) == 0
			})
			if !previewValue(app, func() bool {
				return len(s.outgoing[s.key()]) == 0 && len(s.messageRows) > 0 && s.messageRows[len(s.messageRows)-1].Role == "assistant"
			}) {
				t.Fatal("extra user message at tail")
			}
			first, ok := firstCachedUser(t.Context(), dao, api.NavigationDAO, key)
			if !ok || first.Text != prompt+"\n" || len(userInputAttachments(first)) != 0 || len(first.Attachments) != 4 {
				t.Fatal("removed original message, exposed cards or lost clickable links")
			}
		})
	}
}
