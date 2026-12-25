package codex

import (
	"testing"

	"github.com/monkeyWie/reignhub/internal/config"
	"github.com/monkeyWie/reignhub/internal/events"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestSessionDirectoryOnlyReadsMatchingThreadMetadata(t *testing.T) {
	p := New(config.Config{DataDir: t.TempDir()}, "", events.New())
	cwd := t.TempDir()
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		params := decodeObject(m.Params)
		if m.Method != "thread/read" || params["includeTurns"] != nil {
			t.Errorf("unexpected method or turn request: %s %s", m.Method, m.Params)
		}
		return map[string]any{"thread": map[string]any{"id": "thread", "cwd": cwd}}, nil
	})
	if got, err := p.SessionDirectory(t.Context(), "thread"); err != nil || got != cwd {
		t.Fatal("missing execution directory", got, err)
	}
	if _, err := p.SessionDirectory(t.Context(), "different"); err == nil {
		t.Fatal("accepted another thread's workspace")
	}
}
