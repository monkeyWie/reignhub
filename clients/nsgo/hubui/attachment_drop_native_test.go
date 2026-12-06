//go:build !js

package hubui

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestDroppedFilesReachDraft(t *testing.T) {
	if target := nsgotest.Target(); target == "ios_simulator" || target == "android" {
		t.Skip("desktop drop")
	}
	var s *State
	f := &attachmentFixture{demoAPI: newDemoAPI(), store: assets.New(t.TempDir())}
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		s = newState(cx, f)
		s.target, s.selected = "fixture", Object{"id": "session", "providerId": "pi"}
		s.devices = []Object{{"id": "fixture", "connected": true}}
		s.draft.Set("已有草稿")
		return s.conversation(cx, false)
	}, nsgotest.Size(820, 680))
	dir := t.TempDir()
	var uris []string
	for _, name := range []string{"说明 #1.md", "收据.txt", "记录.md"} {
		filename := filepath.Join(dir, name)
		if err := os.WriteFile(filename, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(filename)}
		if filepath.VolumeName(filename) != "" {
			u.Path = "/" + u.Path
		}
		uris = append(uris, u.String())
	}
	app.DropFiles("id:chat-input", uris[:2]...)
	app.WaitUntil(4*time.Second, func() bool {
		return len(s.uploads) == 2 && s.uploads[0].Status == "ready" && s.uploads[1].Status == "ready"
	})
	app.DropFiles("id:chat-message-list", uris[2])
	app.WaitUntil(4*time.Second, func() bool { return len(s.uploads) == 3 && s.uploads[2].Status == "ready" })
	for i, name := range []string{"说明 #1.md", "收据.txt", "记录.md"} {
		if s.uploads[i].Name != name || string(s.uploads[i].Data) != name {
			t.Fatalf("drop %d yielded %q", i, s.uploads[i].Name)
		}
	}
	if s.draft.GetUntracked() != "已有草稿" || app.Find("id:chat-input").Text != "已有草稿" {
		t.Fatal("the dropped file altered the draft text")
	}
}
