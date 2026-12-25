package agentcli

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/control"
	"github.com/monkeyWie/reignhub/internal/provider"
)

// Return metadata for assistant exports only. No bytes, child paths or
// display instructions accompany the list.
func taskOutputs(turn provider.Turn) []provider.Attachment {
	var out []provider.Attachment
	seen := make(map[string]bool)
	for _, item := range turn.Items {
		if item.Role != "assistant" {
			continue
		}
		for _, a := range item.Attachments {
			if a.State != "ready" || seen[a.ID] || a.Size < 0 || !validDigest(a.ID) || !validDigest(a.SHA256) {
				continue
			}
			seen[a.ID] = true
			a.Name = outputName(a.Name)
			a.Source, a.Inline = "", false
			out = append(out, a)
		}
	}
	return out
}

func validDigest(s string) bool {
	if len(s) != 2*sha256.Size {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func outputName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	name = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune("<>:\"|?*[]`", r) {
			return '_'
		}
		return r
	}, name)
	if name == "." || !filepath.IsLocal(name) || len(name) > 180 {
		return "attachment"
	}
	return name
}

// A fetch is an explicit choice by the parent. Only a link in its ordinary
// reply makes the verified copy visible in that conversation.
func (s *Server) fetch(ctx context.Context, id, fileID string) response {
	select {
	case s.fetching <- struct{}{}:
		defer func() { <-s.fetching }()
	default:
		return response{Error: "Too many concurrent attachment transfers."}
	}
	s.mu.Lock()
	t, ok := s.tasks[id]
	s.mu.Unlock()
	if !ok || t.session == "" || time.Now().After(t.expiry) {
		return response{Error: "Unknown or expired task"}
	}
	ctx, cancel := context.WithDeadline(ctx, t.expiry)
	defer cancel()
	read, stop := context.WithTimeout(ctx, timeout)
	reply := s.readTask(read, id, t, false)
	stop()
	result, ok := reply.Result.(taskResult)
	if !ok || result.State != "completed" || reply.Error != "" {
		return response{Error: "Cannot verify task outputs. Check the task in ReignHub."}
	}
	for _, a := range result.Attachments {
		if a.ID != fileID {
			continue
		}
		path, err := s.saveOutput(ctx, id, t, a)
		if err != nil {
			return response{Error: "Could not retrieve and verify the attachment. Check the device and available disk space."}
		}
		link := "[" + a.Name + "](<" + (&url.URL{Path: filepath.ToSlash(path)}).EscapedPath() + ">)"
		if a.Kind == "image" {
			link = "!" + link
		}
		return response{Result: map[string]string{"path": path, "markdown": link}}
	}
	return response{Error: "Select an attachment ID from this task's completed result."}
}

var errInvalidOutput = errors.New("invalid attachment data")

func (s *Server) readOutput(ctx context.Context, t task, a provider.Attachment, dst io.Writer) error {
	h := sha256.New()
	w := io.MultiWriter(dst, h)
	for offset := int64(0); ; {
		var part assets.Chunk
		params, err := json.Marshal(provider.AttachmentParams{ID: a.ID, Offset: offset})
		if err != nil {
			return err
		}
		r := control.Request{Method: "attachment.read", Provider: t.agent, Session: t.session, Params: params}
		if err := s.call(ctx, t.target, r, &part); err != nil {
			return err
		}
		if part.Offset != offset || part.Size != a.Size || part.SHA256 != a.SHA256 || len(part.Data) > base64.StdEncoding.EncodedLen(assets.ChunkSize) {
			return errInvalidOutput
		}
		b, err := base64.StdEncoding.DecodeString(part.Data)
		if err != nil || int64(len(b)) != min(a.Size-offset, int64(assets.ChunkSize)) {
			return errInvalidOutput
		}
		if _, err = w.Write(b); err != nil {
			return err
		}
		offset += int64(len(b))
		if part.EOF != (offset == a.Size) {
			return errInvalidOutput
		}
		if part.EOF {
			if hex.EncodeToString(h.Sum(nil)) != a.SHA256 {
				return errInvalidOutput
			}
			return ctx.Err()
		}
	}
}

// Keep selected originals independent of task expiry. Ordinary file links
// can still be opened long after their source device disconnects.
func (s *Server) saveOutput(ctx context.Context, id string, t task, a provider.Attachment) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return "", errInvalidOutput
	}
	dir := filepath.Join(home, ".reignhub", "outputs", assets.Hash([]byte(id+a.SHA256)))
	if err = os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	name := filepath.Join(dir, a.Name)
	if verifiedOutput(ctx, name, a) {
		return name, nil
	}
	f, err := os.CreateTemp(dir, ".partial-")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name())
	err = s.readOutput(ctx, t, a, f)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	// Publish atomically without replacing a local edit or a concurrent fetch.
	if err = os.Link(f.Name(), name); err != nil && !verifiedOutput(ctx, name, a) {
		return "", err
	}
	return name, nil
}

func verifiedOutput(ctx context.Context, path string, a provider.Attachment) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != a.Size {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 64<<10)
	for ctx.Err() == nil {
		n, err := f.Read(buf)
		h.Write(buf[:n])
		if err == io.EOF {
			return hex.EncodeToString(h.Sum(nil)) == a.SHA256
		}
		if err != nil {
			return false
		}
	}
	return false
}
