//go:build (darwin && !ios) || (linux && !android)

package agentcli

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/delegation"
	"github.com/monkeyWie/reignhub/internal/provider"
)

type outputHub struct {
	*eventHub
	store       *assets.Store
	output      provider.Attachment
	corrupt     atomic.Bool
	sentImages  chan []string
	full, thumb atomic.Int32
}

func (h *outputHub) Call(ctx context.Context, target string, r control.Request) (any, error) {
	if strings.HasPrefix(r.Method, "attachment.") {
		var params provider.AttachmentParams
		if err := json.Unmarshal(r.Params, &params); err != nil {
			return nil, err
		}
		if r.Method == "attachment.read" {
			if params.Thumbnail {
				h.thumb.Add(1)
			} else {
				h.full.Add(1)
			}
		}
		result, err := h.store.Handle(ctx, assets.Scope(r.Provider, r.Session), r.Method, params)
		if part, ok := result.(assets.Chunk); ok && h.corrupt.Load() {
			part.Data = "YmFk"
			return part, err
		}
		return result, err
	}
	if target == "local" && r.Method == "providers" {
		return []provider.Status{{ID: "claude-code", Enabled: true, Capabilities: provider.Capabilities{ImageInput: true}}}, nil
	}
	if target == "local" && r.Method == "send" {
		h.sentImages <- r.Attachments
	}
	value, err := h.eventHub.Call(ctx, target, r)
	if target == "remote" && r.Method == "transcript" && err == nil && !h.changed.Load() {
		history := value.(provider.Transcript)
		items := history.Turns[0].Items
		input := h.output
		input.ID = assets.Hash([]byte("private-input"))
		items[0].Attachments = []provider.Attachment{input}
		other := h.output
		other.ID = assets.Hash([]byte("draft"))
		other.Name = "draft.png"
		items[2] = provider.Item{Role: "assistant", Type: "imageGeneration", Attachments: []provider.Attachment{other, h.output, h.output}}
		return history, nil
	}
	return value, err
}

func TestDelegationImages(t *testing.T) {
	for _, mode := range []string{"image", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			old, events, ctx := eventServer(t)
			t.Setenv(delegation.Environment, delegation.Origin("claude-code", "parent"))
			store := assets.New(t.TempDir())
			var raw bytes.Buffer
			if err := png.Encode(&raw, image.NewRGBA(image.Rect(0, 0, 700, 480))); err != nil {
				t.Fatal(err)
			}
			src := filepath.Join(t.TempDir(), "结果 #1.png")
			if err := os.WriteFile(src, raw.Bytes(), 0600); err != nil {
				t.Fatal(err)
			}
			a := store.Import(ctx, assets.Scope("codex", "session"), "proof", src, true)
			if !a.Thumbnail {
				t.Fatal("fixture requires a thumbnail")
			}
			a.Source = src
			h := &outputHub{eventHub: events, store: store, output: a, sentImages: make(chan []string, 2)}
			h.corrupt.Store(mode == "corrupt")
			s := restartController(t, old, h)
			id := launch(t)
			expectLink(t, ctx, s, "inProgress")
			if result := execute([]string{"status", id}, nil); result.Result.(map[string]any)["attachments"] != nil {
				t.Fatal("published a partial result")
			}
			h.stopped.Store(true)
			h.log.Reset()
			expectLink(t, ctx, s, "completed")

			if h.full.Load() != 0 || h.sent.Load() != 1 || h.notices.Load() != 0 {
				t.Fatal("unrequested original or repeated write")
			}
			if h.thumb.Load() != 0 || len(h.sentImages) > 0 {
				t.Fatal("automatically included a thumbnail")
			}
			result := execute([]string{"wait", id}, nil)
			list := result.Result.(map[string]any)["attachments"].([]any)
			if len(list) != 2 || list[1].(map[string]any)["id"] != a.ID || list[1].(map[string]any)["source"] != nil {
				t.Fatal("incorrect output list")
			}
			if execute([]string{"fetch", id, assets.Hash([]byte("private-input"))}, nil).Error == "" {
				t.Fatal("exposed a private input")
			}
			if h.thumb.Load() != 0 || h.full.Load() != 0 {
				t.Fatal("status transferred attachment data")
			}
			fetch := func() response { return execute([]string{"fetch", id, a.ID}, nil) }
			r := fetch()
			if mode == "corrupt" {
				if r.Error == "" || r.Result != nil {
					t.Fatal("corrupt fetch published")
				}
				h.corrupt.Store(false)
				r = fetch()
			}
			if r.Error != "" {
				t.Fatal(r.Error)
			}
			path := r.Result.(map[string]any)["path"].(string)
			if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, raw.Bytes()) || path == src {
				t.Fatal("wrong retrieved file")
			}
			count := h.full.Load()
			if fetch().Error != "" || count != h.full.Load() {
				t.Fatal("did not reuse verified result")
			}
			h.changed.Store(true)
			if fetch().Error == "" {
				t.Fatal("cached output survived an unrelated turn")
			}
			s.Close()
			if _, err := s.db.Exec("DELETE FROM delegation_tasks"); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
			parent := assets.New(t.TempDir())
			scope := assets.Scope("claude-code", "parent")
			message := provider.Item{ID: "answer", Role: "assistant", Type: "agentMessage", Text: "Final result\n" + r.Result.(map[string]any)["markdown"].(string)}
			parent.ExportMessageLinks(ctx, scope, t.TempDir(), "parent-turn", &message, nil)
			if len(message.Attachments) != 1 || message.Attachments[0].SHA256 != a.SHA256 || !message.Attachments[0].Inline || message.Attachments[0].Name != a.Name {
				t.Fatal("selected result did not render as an ordinary parent image")
			}
		})
	}
}
