package hubui

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

type userLinkFixture struct {
	*downloadFixture
	resolves atomic.Int32
}

func (f *userLinkFixture) document() Object {
	a := f.attachment()
	a["id"], a["name"], a["source"], a["kind"], a["mime"] = "linked", "report.md", "docs/report.md", "file", "text/markdown"
	return a
}

func (f *userLinkFixture) Call(ctx context.Context, method string, p Object, target string, r Object) (any, error) {
	if method == "client.call" && str(r, "method") == "attachment.resolve" {
		f.resolves.Add(1)
		params := object(r["params"])
		if target != "remote" || str(r, "provider") != "codex-app" || str(r, "session") != "fixture" || str(r, "turn") != "turn" || str(params, "item") != "prompt" || str(params, "source") != "docs/report.md" {
			return nil, errors.New("wrong message link scope")
		}
		return f.document(), nil
	}
	return f.downloadFixture.Call(ctx, method, p, target, r)
}

func userMessageLinkFixture(t *testing.T, f *userLinkFixture, m Message) (*nsgotest.App, *State) {
	t.Helper()
	var s *State
	app := startRenderedView(t, func(cx *core.Scope) core.Node {
		cx.SetTheme(core.DefaultTheme())
		s = newState(cx, f)
		s.target, s.selected = "remote", Object{"id": "fixture", "providerId": "codex-app", "cwd": "/workspace"}
		return core.View{Style: fill, Children: []core.Node{s.message(cx, func() Message { return m }), core.Dynamic(func(cx *core.Scope) core.Node { return s.dialogView(cx, s.dialog.Get()) })}}
	}, nsgotest.Size(360, 720), nsgotest.Environment(core.Environment{OS: core.OSAndroid, Idiom: core.IdiomPhone}), nsgotest.Measure())
	return app, s
}

func TestUserDocumentLinkOpensWithoutAttachmentCard(t *testing.T) {
	for _, cached := range []bool{false, true} {
		t.Run(choose(cached, "cached", "new"), func(t *testing.T) {
			f := &userLinkFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: []byte("# Document preview\n")}}
			m := Message{ID: "turn|prompt", Role: "user", Turn: "turn", Text: "[report](<docs/report.md>) needs review"}
			if cached {
				m.Attachments = []Object{f.document()}
			}
			app, _ := userMessageLinkFixture(t, f, m)
			check := func() {
				t.Helper()
				if app.Exists("id:attachment-linked") || app.Exists("id:attachments-turn|prompt") {
					t.Fatal("a user link created an attachment card")
				}
			}
			check()
			if f.resolves.Load() != 0 || f.reads.Load() != 0 {
				t.Fatal("viewing the message fetched its target")
			}
			for range 2 {
				app.PressAt("text:report", core.Point{X: 10, Y: 8})
				app.WaitFor("text:Document preview", 2*time.Second)
				app.Press("id:text-preview-close")
				app.WaitForGone("id:text-preview-scroll", time.Second)
				check()
			}
			if f.resolves.Load() != choose(cached, int32(0), int32(1)) {
				t.Fatal("unexpected link lookups", f.resolves.Load())
			}
		})
	}
}

func TestUserLinkedPhotoStaysOutsideUploadGallery(t *testing.T) {
	f := &userLinkFixture{downloadFixture: &downloadFixture{demoAPI: newDemoAPI(), data: gridPhotoPNG(t, 120, 80)}}
	photo := func(id, source string, inline bool) Object {
		a := f.attachment()
		a["id"], a["name"], a["kind"], a["source"], a["mime"], a["inline"] = id, id+".png", "image", source, "image/png", inline
		return a
	}
	m := Message{ID: "turn|prompt", Role: "user", Turn: "turn", Text: "[photo](linked.png)\n\n![embedded](embed.png)", Attachments: []Object{
		photo("linked", "linked.png", false), photo("upload", "/host/inputs/id/photo.png", false), photo("embed", "embed.png", true),
		{"id": "upload-file", "name": "input.pdf", "kind": "file", "source": "/host/inputs/id/input.pdf", "state": "ready"},
	}}
	app, s := userMessageLinkFixture(t, f, m)
	app.WaitFor("id:attachment-upload", time.Second)
	app.WaitFor("id:attachment-upload-file", time.Second)
	app.WaitFor("id:attachment-embed", time.Second)
	if app.Exists("id:attachment-linked") {
		t.Fatal("a linked image appeared above the message")
	}
	for _, id := range []string{"upload", "linked", "embed"} {
		if id == "linked" {
			app.PressAt("text:photo", core.Point{X: 10, Y: 8})
		} else {
			app.Press("id:attachment-" + id)
		}
		app.WaitFor("id:preview-image", 2*time.Second)
		if got := str(s.preview[s.previewIndex.GetUntracked()], "id"); got != id {
			t.Fatal("preview opened the wrong image", id, got)
		}
		if id != "linked" {
			for _, a := range s.preview {
				if str(a, "id") == "linked" {
					t.Fatal("link leaked into the gallery")
				}
			}
		}
		app.Press("id:preview-close")
		app.WaitForGone("id:preview-image", time.Second)
	}
}

func TestUserInputAttachmentsMatchOnlyRenderedDestinations(t *testing.T) {
	const source = "docs/report%20draft.md"
	attachments := []Object{
		{"id": "native", "kind": "image", "source": "/user/photo.png"},
		{"id": "derived", "kind": "file", "source": source},
		{"id": "inline", "kind": "image", "source": "embedded.png", "inline": true},
		{"id": "upload", "kind": "file", "source": "/host/inputs/id/file.pdf"},
		{"id": "pasted", "kind": "image"},
	}
	m := Message{Role: "user", Attachments: attachments, Text: "# Files mentioned by the user:\n\n## photo.png: /user/photo.png\n\n## My request:\n" +
		"Review [report][doc], [photo](/user/photo.png) and [input](/host/inputs/id/file.pdf).\n\n[doc]: " + source + "\n\n![image](embedded.png)\n\n" +
		"ReignHub 上传的附件（已保存在本机，可按需读取）：\n- [file.pdf](</host/inputs/id/file.pdf>)"}
	got := userInputAttachments(m)
	if len(got) != 3 || str(got[0], "id") != "native" || str(got[1], "id") != "upload" || str(got[2], "id") != "pasted" {
		t.Fatalf("lost a native input or included a Markdown resource: %v", got)
	}
	if str(messageAttachment(m, source), "id") != "derived" || str(messageAttachment(m, "embedded.png"), "id") != "inline" {
		t.Fatal("filter changed the original message")
	}
	m.Role = "assistant"
	if len(userInputAttachments(m)) != len(attachments) {
		t.Fatal("filtered an Agent reply")
	}
}
