package agents

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func TestManagedFileLinkDownload(t *testing.T) {
	ctx := t.Context()
	s := assets.New(t.TempDir())
	p := New(ctx, "fixture", config.Agent{}, t.TempDir(), s)
	defer p.Close()
	cwd := t.TempDir()
	file := filepath.Join(t.TempDir(), "update.apk")
	if err := os.WriteFile(file, []byte("payload"), 0600); err != nil {
		t.Fatal(err)
	}
	src := filepath.ToSlash(file)
	link := "[update](<" + src + ">)"
	sessionID := "thread"
	p.sessions[sessionID] = &session{}
	p.sessions[sessionID].Session = provider.Session{ID: sessionID, CWD: cwd}
	p.replaceHistory(sessionID, []provider.Turn{{ID: "turn", Items: []provider.Item{
		{ID: "request", Role: "user", Type: "userMessage", Text: link},
		{ID: "answer", Role: "assistant", Type: "agentMessage", Text: link},
	}}})
	if err := p.persist(sessionID); err != nil {
		t.Fatal(err)
	}
	resolve := func(item, path string) *provider.Attachment {
		a, err := p.ResolveMessageLink(ctx, sessionID, "turn", item, path)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if resolve("request", src) != nil || resolve("other", src) != nil {
		t.Fatal("untrusted message exported a file")
	}
	a := resolve("answer", src)
	if a == nil || a.State != "ready" || resolve("answer", src+".bak") != nil {
		t.Fatal("cached link resolution failed", a)
	}
	tr, err := p.Transcript(ctx, sessionID, "")
	if err != nil {
		t.Fatal(err)
	}
	rows := tr.Turns[0].Items
	if len(rows[0].Attachments) != 0 || len(rows[1].Attachments) != 1 || rows[1].Attachments[0].ID != a.ID {
		t.Fatal("unexpected transcript exports", rows)
	}
	v, err := s.Handle(ctx, assets.Scope(p.id, sessionID), "attachment.read", assets.Params{ID: a.ID})
	if err != nil || v.(assets.Chunk).Data != base64.StdEncoding.EncodeToString([]byte("payload")) {
		t.Fatal("read failed", err)
	}
}
