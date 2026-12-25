package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/provider"
)

func writePiFixture(t *testing.T, path, cwd string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := json.NewEncoder(f).Encode(map[string]any{"type": "session", "version": 3, "id": "ab01", "timestamp": "2026-01-01T00:00:00Z", "cwd": cwd}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"message","id":"b1","parentId":null,"timestamp":"2026-01-01T00:00:02Z","message":{"role":"user","content":[{"type":"text","text":"Existing Pi question"}],"timestamp":1767225602000}}
{"type":"message","id":"b2","parentId":"b1","timestamp":"2026-01-01T00:00:03Z","message":{"role":"assistant","content":[{"type":"text","text":"Existing reply"}],"model":"fixture","provider":"fixture","api":"fixture","stopReason":"stop","timestamp":1767225603000}}
`); err != nil {
		t.Fatal(err)
	}
}

func TestPiNativeDirectory(t *testing.T) {
	dir, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "sessions", "--project--", "existing.jsonl")
	writePiFixture(t, path, cwd)
	p := fixtureProvider(t, "pi", dir, false)
	ctx := t.Context()
	page, err := p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("list=%v, err=%v", page, err)
	}
	row := page.Sessions[0]
	if row.Title != "Existing Pi question" || row.CWD != cwd || row.RecencyAt != 1767225603000 || p.sessions[row.ID].runtime != nil {
		t.Fatal("incorrect or eager directory result", row)
	}
	tr, err := p.Transcript(ctx, row.ID, "")
	if err != nil || len(tr.Turns) != 1 || tr.Turns[0].Items[0].Text != "old question" {
		t.Fatal("native replay failed", err)
	}

	preview := p.sessions[row.ID].runtime.(*piRuntime).previewFile
	if preview == "" {
		t.Fatal("history opened the original file")
	}
	if err := p.Send(ctx, row.ID, "fixture response"); err != nil {
		t.Fatal(err)
	}
	eventually(t, func() bool {
		p.mu.Lock()
		defer p.mu.Unlock()
		return !p.sessions[row.ID].sending
	})
	if rt := p.sessions[row.ID].runtime.(*piRuntime); rt.previewFile != "" || rt.native != path {
		t.Fatal("send did not resume the original Pi session")
	}
	if _, err := os.Stat(preview); !os.IsNotExist(err) {
		t.Fatal("preview file remained after handoff", err)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	// A standalone tool result may exceed the metadata reader's row limit.
	_, err = f.WriteString(`{"type":"custom","data":"` + strings.Repeat("a", 2<<20) + `"}` + "\n" + `{"type":"session_info","id":"n","parentId":"b2","name":"Renamed"}` + "\n")
	if err != nil {
		t.Fatal(err)
	}
	f.Close()
	if err := p.discover(ctx); err != nil {
		t.Fatal(err)
	}
	page, err = p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 || page.Sessions[0].ID != row.ID || page.Sessions[0].Title != "Renamed" {
		t.Fatalf("rename=%v, err=%v", page, err)
	}
	if err := p.RemoveSession(ctx, row.ID, provider.RemovalOptions{}); err != nil {
		t.Fatal(err)
	}
	restarted := fixtureProvider(t, "pi", dir, false)
	page, err = restarted.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 0 {
		t.Fatalf("detached session reappeared, err=%v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("detach changed the Pi file", err)
	}
}

func TestPiFlatDirectory(t *testing.T) {
	root, cwd := t.TempDir(), t.TempDir()
	settings, _ := json.Marshal(map[string]string{"sessionDir": root})
	agent := t.TempDir()
	if err := os.WriteFile(filepath.Join(agent, "settings.json"), settings, 0600); err != nil {
		t.Fatal(err)
	}
	writePiFixture(t, filepath.Join(root, "external.jsonl"), cwd)
	r := &piRuntime{host: &Provider{def: config.Agent{Env: map[string]string{"PI_CODING_AGENT_DIR": agent}}}}
	rows, err := r.Discover(t.Context())
	if err != nil || len(rows) != 1 {
		t.Fatalf("flat directory=%v, err=%v", rows, err)
	}
	r.host.def.Args = []string{"--session-dir", t.TempDir()}
	rows, err = r.Discover(t.Context())
	if err != nil || len(rows) != 0 {
		t.Fatalf("explicit directory=%v, err=%v", rows, err)
	}
}

func TestInstalledPiNativeSessionReplay(t *testing.T) {
	cli := os.Getenv("REIGN_AGENT_SMOKE_COMMAND")
	if cli == "" || os.Getenv("REIGN_AGENT_SMOKE_PROTOCOL") != "pi" {
		t.Skip("requires an installed Pi")
	}
	agent, cwd := t.TempDir(), t.TempDir()
	path := filepath.Join(agent, "sessions", "--fixture--", "existing.jsonl")
	writePiFixture(t, path, cwd)
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := New(t.Context(), "pi", config.Agent{Protocol: "pi", Command: cli, Env: map[string]string{"PI_CODING_AGENT_DIR": agent}}, t.TempDir(), nil)
	defer p.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	page, err := p.Sessions(ctx, "")
	if err != nil || len(page.Sessions) != 1 {
		t.Fatalf("discovery err=%v, rows=%d", err, len(page.Sessions))
	}
	tr, err := p.Transcript(ctx, page.Sessions[0].ID, "")
	if err != nil || len(tr.Turns) != 1 || len(tr.Turns[0].Items) != 2 || tr.Turns[0].Items[1].Text != "Existing reply" {
		t.Fatalf("native history did not match fixture, err=%v, turns=%d", err, len(tr.Turns))
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatal("reading a Pi session changed its native file", err)
	}
}
