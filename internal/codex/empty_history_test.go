package codex

import (
	"github.com/monkeyWie/reignhub/internal/rpc"
	"os"
	"path/filepath"
	"testing"
)

func TestUnsupportedTurnsRequiresVerifiedEmptyRollout(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("CODEX_HOME", dir)
	folder := filepath.Join(dir, "sessions")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	meta := thread{ID: "fixture", Path: filepath.Join(folder, "fixture.jsonl")}
	meta.Status.Type = "idle"
	err := &rpc.Error{Code: -32601, Message: "list_turns is not supported yet"}
	p := new(Provider)
	const record = `{"type":"session_meta","payload":{"id":"fixture"}}`
	for _, fixture := range []struct {
		name, records string
		empty         bool
	}{
		{"metadata", record, true},
		{"existing turn", record + "\n" + `{"type":"event_msg"}`, false},
		{"another thread", `{"type":"session_meta","payload":{"id":"other"}}`, false},
		{"corrupt metadata", record + "{", false},
	} {
		t.Run(fixture.name, func(t *testing.T) {
			if e := os.WriteFile(meta.Path, []byte(fixture.records), 0600); e != nil {
				t.Fatal(e)
			}
			if p.emptyThreadHistory(meta, meta.ID, err) != fixture.empty {
				t.Fatal("incorrect empty history decision")
			}
		})
	}
}
