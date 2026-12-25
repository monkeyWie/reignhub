//go:build !js

package hubui

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/codex"
	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type boundedDownloadWriter struct {
	io.Writer
	writes int
}

func (w *boundedDownloadWriter) Write(data []byte) (int, error) {
	if len(data) > chunksPerDownloadBlock*downloadChunkSize {
		return 0, fmt.Errorf("unbounded download write: %d", len(data))
	}
	w.writes++
	return w.Writer.Write(data)
}

// Exercise the host export, scoped RPC, streamed staging file and digest
// together. Neither the test input nor the saved output is buffered in full.
func TestStreamLargeAgentDownload(t *testing.T) {
	const agent, session = "codex-app", "chat"
	const size = (64 << 20) + 17
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	path := filepath.Join(home, "Downloads", "build.zip")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := file.Truncate(size); err != nil {
		t.Fatal(err)
	}
	for offset := int64(0); offset < size; offset += downloadChunkSize {
		if _, err := file.WriteAt([]byte{byte(offset / downloadChunkSize)}, offset); err != nil {
			t.Fatal(err)
		}
	}
	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		t.Fatal(err)
	}
	expected := hex.EncodeToString(sum.Sum(nil))
	store := assets.New(t.TempDir())
	row := provider.Item{ID: "answer", Type: "agentMessage", Role: "assistant", Text: "[build](<" + filepath.ToSlash(path) + ">)"}
	scope := assets.Scope(agent, session)
	store.ExportMessageLinks(t.Context(), scope, t.TempDir(), "turn", &row, nil)
	if len(row.Attachments) != 1 {
		t.Fatal("missing export")
	}
	a := row.Attachments[0]
	if a.State != "ready" || a.Size != size || a.SHA256 != expected {
		t.Fatal(a.State, a.Size, a.SHA256)
	}
	store = assets.New(store.Root)
	host := &control.Dispatcher{Providers: map[string]provider.Provider{agent: codex.New(config.Config{}, "", nil, store)}, Assets: store}
	s := &State{api: &linkHost{demoAPI: newDemoAPI(), host: host}}
	meta := Object{"id": a.ID, "name": a.Name, "kind": a.Kind, "state": a.State, "sha256": a.SHA256, "size": a.Size}
	if _, err := s.attachmentBytes(t.Context(), "remote", agent, session, meta, false); err == nil {
		t.Fatal("accepted oversized preview")
	}
	tmp, err := newDownloadTemp(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer tmp.remove()
	w := &boundedDownloadWriter{Writer: tmp}
	var received int64
	err = s.writeDownload(t.Context(), "remote", agent, session, meta, w, func(n, total int64) {
		if total != size || n <= received || n > size {
			t.Errorf("invalid progress %d -> %d of %d", received, n, total)
		}
		received = n
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := tmp.close(); err != nil {
		t.Fatal(err)
	}
	if received != size || w.writes < 2 {
		t.Fatal(received, w.writes)
	}
	saved, err := os.Open(tmp.Name())
	if err != nil {
		t.Fatal(err)
	}
	defer saved.Close()
	sum.Reset()
	if n, err := io.Copy(sum, saved); err != nil || n != size || hex.EncodeToString(sum.Sum(nil)) != expected {
		t.Fatal(n, err, "saved digest mismatch")
	}
}
