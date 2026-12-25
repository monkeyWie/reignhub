package assets

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

func MessageLinkRef(turn, item, source string) string {
	return turn + "/" + item + "/link/" + source
}

// UploadHeader introduces the host-generated list of session inputs on
// providers that represent uploaded files as text.
const UploadHeader = "ReignHub 上传的附件（已保存在本机，可按需读取）：\n"

// ResolveUserLink authorizes a single click against the stored user message.
// Ordinary links have no place in the transcript's list of uploaded files.
func (s *Store) ResolveUserLink(ctx context.Context, scope, cwd, turn string, item provider.Item, source string, reserved func(string) (string, bool)) (*provider.Attachment, error) {
	if source == "" || item.Role != "user" {
		return nil, nil
	}
	item.Attachments = nil
	s.exportMessageLinks(ctx, scope, cwd, turn, &item, reserved, source)
	if len(item.Attachments) == 0 {
		return nil, ctx.Err()
	}
	return &item.Attachments[0], nil
}

// ExportMessageLinks parses the host's own message. Only a link in an Agent
// reply can name an ordinary file outside the session workspace. A provider
// may reserve a namespace for thread-private artifacts.
func (s *Store) ExportMessageLinks(ctx context.Context, scope, cwd, turn string, item *provider.Item, reserved func(string) (string, bool)) {
	s.exportMessageLinks(ctx, scope, cwd, turn, item, reserved, "")
}

func (s *Store) exportMessageLinks(ctx context.Context, scope, cwd, turn string, item *provider.Item, reserved func(string) (string, bool), requested string) {
	agent := item.Role == "assistant" && item.Type == "agentMessage"
	if s == nil || (!agent && item.Role != "user") || len(item.Text) > 1<<20 || !strings.Contains(item.Text, "[") {
		return
	}
	// Only the generated suffix is eligible to describe uploads. In
	// particular, a quoted conversation can itself contain links.
	var uploads string
	if !agent && requested == "" {
		if i := strings.LastIndex(item.Text, UploadHeader); i >= 0 && (i == 0 || item.Text[i-1] == '\n') {
			uploads = item.Text[i+len(UploadHeader):]
		}
	}
	if !agent && requested == "" && uploads == "" && !strings.Contains(item.Text, "![") {
		return
	}
	tree := goldmark.DefaultParser().Parse(text.NewReader([]byte(item.Text)))
	_ = ast.Walk(tree, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if ctx.Err() != nil || len(item.Attachments) >= 32 {
			return ast.WalkStop, nil
		}
		if !entering {
			return ast.WalkContinue, nil
		}
		var source string
		inline := false
		upload := false
		switch link := node.(type) {
		case *ast.Image:
			source, inline = string(link.Destination), true
		case *ast.Link:
			upload = !agent && requested == ""
			if upload && uploads == "" {
				return ast.WalkContinue, nil
			}
			source = string(link.Destination)
			if path, location := filelink.Path(source); location {
				if !filelink.IsMarkdown(path) {
					return ast.WalkContinue, nil
				}
				inline = true
			}
		default:
			return ast.WalkContinue, nil
		}
		if requested != "" && requested != source {
			return ast.WalkContinue, nil
		}
		for _, a := range item.Attachments {
			if a.Source == source {
				return ast.WalkContinue, nil
			}
		}
		path := filelink.Resolve(source, cwd)
		if path == "" || !filepath.IsAbs(path) || strings.HasPrefix(filepath.VolumeName(path), `\\`) {
			return ast.WalkContinue, nil
		}
		// The store verifies the upload ID and filename in this session.
		// Quoted history and user-authored links never stand in for uploads.
		input := inside(filepath.Join(s.Root, "inputs"), path)
		if upload && (!input || !strings.Contains(uploads, "](<"+source+">)")) {
			return ast.WalkContinue, nil
		}
		root := ""
		if reserved != nil {
			if dir, private := reserved(path); private {
				if dir == "" {
					return ast.WalkContinue, nil
				}
				if agent && filelink.IsRasterImage(path) {
					root = dir
				}
			}
		}
		if root == "" {
			switch {
			case inside(cwd, path):
				root = cwd
			case input || agent && inside(s.Root, path):
				root = s.Root
			case !agent:
				return ast.WalkContinue, nil
			}
		}
		// A directory is a navigation destination, never a downloadable file.
		// Preserve missing-file feedback when the destination cannot be inspected.
		if agent && !inline {
			if info, err := os.Stat(path); err == nil && !info.Mode().IsRegular() {
				return ast.WalkContinue, nil
			}
		}
		ref := MessageLinkRef(turn, item.ID, source)
		var a provider.Attachment
		if root != "" {
			a = s.ImportFile(ctx, scope, ref, path, root, inline)
		} else {
			// Bind the export to the named regular file. Snapshot transient
			// images so that history can still display them after cleanup.
			base := outputBase(path)
			if filelink.IsRasterImage(path) {
				a = s.SnapshotRasterFile(ctx, scope, ref, path, base, inline)
			} else {
				a = s.importSource(ctx, scope, ref, path, base, inline, indexExact)
			}
		}
		if upload && a.State != "ready" {
			return ast.WalkContinue, nil
		}
		a.Source = source
		item.Attachments = append(item.Attachments, a)
		return ast.WalkContinue, nil
	})
}

func inside(root, path string) bool {
	if !filepath.IsAbs(root) {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// Check all components below an OS-owned base, including a Downloads or
// project directory redirected by a symlink. On macOS /tmp itself is an alias.
func outputBase(path string) string {
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, os.TempDir(), "/tmp"} {
		if inside(root, path) {
			return root
		}
	}
	return filepath.VolumeName(path) + string(filepath.Separator)
}
