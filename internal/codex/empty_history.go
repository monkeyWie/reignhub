package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/monkeyWie/reignhub/internal/rpc"
)

// This path is reachable only for an idle thread listed by our live private
// server. A successful resume or an ordinary native rejection takes precedence.
func (p *Provider) rejoinEmptyThread(ctx context.Context, c *rpc.Client, t thread, resumeErr error) (*rpc.Client, error) {
	var native *rpc.Error
	if errors.As(resumeErr, &native) && native.Code == -32600 && native.Message == "no rollout found for thread id "+t.ID {
		// Full read flushes the metadata for this still-loaded thread. Only
		// retry the listener subscription, never the user's command.
		err := c.Call(ctx, "thread/read", map[string]any{"threadId": t.ID, "includeTurns": true}, nil)
		if (err != nil && !listTurnsUnsupported(err)) || p.loadedRuntimeClient(t.ID) != c {
			return nil, resumeErr
		}
		var client *rpc.Client
		client, resumeErr = p.resumeThread(ctx, c, t.ID)
		if resumeErr == nil {
			return client, nil
		}
	}
	// This version attaches its listener before hydrating the turn list.
	if !listTurnsUnsupported(resumeErr) || !metadataOnlyRollout(t, t.ID) {
		return nil, resumeErr
	}
	var metadata json.RawMessage
	if err := c.Call(ctx, "thread/read", map[string]any{"threadId": t.ID}, &metadata); err != nil {
		return nil, err
	}
	return p.registerSubscription(c, t.ID, metadata, true)
}

func listTurnsUnsupported(err error) bool {
	var native *rpc.Error
	return errors.As(err, &native) && native.Code == -32601 && native.Message == "list_turns is not supported yet"
}

func (p *Provider) emptyThreadHistory(t thread, id string, err error) bool {
	if unmaterializedTurns(err, id) {
		return p.isCreatedThread(id) || p.loadedRuntimeClient(id) != nil
	}
	return listTurnsUnsupported(err) && metadataOnlyRollout(t, id)
}

// An empty native resume can persist a single session_meta record and then
// report list_turns as unsupported. Verify that record before treating the
// error as an empty page. Any additional record or unreadable file fails closed.
func metadataOnlyRollout(t thread, id string) bool {
	if t.ID != id || id == "" || t.Preview != "" || t.Status.Type != "idle" {
		return false
	}
	dir := filepath.Join(codexProjectHome(), "sessions")
	name, err := filepath.Rel(dir, t.Path)
	if err != nil || !filepath.IsLocal(name) {
		return false
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return false
	}
	defer root.Close()
	f, err := root.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	const maxMetadata = 256 << 10
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxMetadata {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxMetadata+1))
	if err != nil || len(raw) > maxMetadata {
		return false
	}
	var record struct {
		Type    string
		Payload struct{ ID string }
	}
	return json.Unmarshal(raw, &record) == nil && record.Type == "session_meta" && record.Payload.ID == id
}
