package codex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/rpc"
)

func TestTranscriptAttachmentsAndSourceLifetime(t *testing.T) {
	cwd := t.TempDir()
	image := filepath.Join(cwd, "clipboard.png")
	png, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jRZkAAAAASUVORK5CYII=")
	os.WriteFile(image, png, 0600)
	file := filepath.Join(cwd, "report.txt")
	os.WriteFile(file, []byte("fixture"), 0600)
	outside := filepath.Join(t.TempDir(), "private.txt")
	os.WriteFile(outside, []byte("private"), 0600)
	os.Symlink(outside, filepath.Join(cwd, "escape.txt"))
	items := []any{
		map[string]any{"id": "native", "type": "userMessage", "content": []any{map[string]string{"type": "localImage", "path": image}}},
		map[string]any{"id": "mentioned", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": "\n# Files mentioned by the user:\n\n## report.txt: " + file + "\n\n## My request:\nread file"}}},
		map[string]any{"id": "markdown", "type": "agentMessage", "text": "![image](clipboard.png)\n\n[report](report.txt)\n\n[denied](escape.txt)\n\n```\n![example](nonexistent.png)\n```"},
		map[string]any{"id": "generated", "type": "imageGeneration", "savedPath": image},
	}
	raw, _ := json.Marshal(map[string]any{"id": "t", "status": "completed", "items": items})
	p := &Provider{assets: assets.New(t.TempDir())}
	turn := normalizeTurn(raw)
	p.attachments(context.Background(), "s", cwd, &turn, raw)
	if len(turn.Items) != 4 {
		t.Fatal("items missing", len(turn.Items))
	}
	if turn.Items[0].Text != "" || len(turn.Items[0].Attachments) != 1 {
		t.Fatal("attachment-only user message lost")
	}
	if len(turn.Items[1].Attachments) != 1 || turn.Items[1].Attachments[0].Name != "report.txt" {
		t.Fatal("desktop preamble not recognized")
	}
	if len(turn.Items[2].Attachments) != 2 || !turn.Items[2].Attachments[0].Inline {
		t.Fatalf("Markdown AST export incorrect: %+v", turn.Items[2].Attachments)
	}
	if turn.Items[3].Role != "assistant" || len(turn.Items[3].Attachments) != 1 {
		t.Fatal("generated image not visible")
	}
	os.Remove(image)
	next := normalizeTurn(raw)
	p.attachments(context.Background(), "s", cwd, &next, raw)
	if next.Items[0].Attachments[0].State != "ready" {
		t.Fatal("temp image not archived")
	}
	// Build Codex's actual input payload without sending a model instruction.
	input, e := p.attachmentInput("s", "", []string{turn.Items[0].Attachments[0].ID, turn.Items[1].Attachments[0].ID})
	if e != nil || len(input) != 2 {
		t.Fatal(input, e)
	}
	encoded, _ := json.Marshal(input)
	if !strings.Contains(string(encoded), `"type":"localImage"`) || !strings.Contains(string(encoded), "report.txt") {
		t.Fatal("bad Codex input")
	}
	if _, e = p.attachmentInput("different", "", []string{turn.Items[0].Attachments[0].ID}); e == nil {
		t.Fatal("cross-session send allowed")
	}
}

func TestSourceLocationLinksStayInText(t *testing.T) {
	cwd := t.TempDir()
	readme := filepath.Join(cwd, "example.go")
	// File URLs use forward slashes and an empty authority, including on Windows.
	readmeURL := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(readme), "/")}
	if err := os.WriteFile(readme, []byte("# Example\n"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &Provider{assets: assets.New(t.TempDir())}
	for _, tc := range []struct {
		name, destination string
		wantAttachments   int
	}{
		{"relative line", "example.go:3", 0},
		{"absolute line", readme + ":3", 0},
		{"line and column", readme + ":3:5", 0},
		{"file URL line", readmeURL.String() + ":3", 0},
		{"line anchor", "example.go#L3", 0},
		{"line range", "example.go#L3-L8", 0},
		{"line column range", "example.go#L3C2-L8C5", 0},
		{"download", "example.go", 1},
		{"missing download", "report.pdf", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := "See [README](" + tc.destination + ")."
			raw, err := json.Marshal(map[string]any{
				"id": "turn", "status": "completed", "items": []any{
					// Reasoning content is an array of strings; it must not
					// prevent attachments in other items from being parsed.
					map[string]any{"id": "reasoning", "type": "reasoning", "summary": []string{"Summary"}, "content": []string{"Internal content"}},
					map[string]any{"id": "answer", "type": "agentMessage", "text": message},
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			turn := normalizeTurn(raw)
			p.attachments(context.Background(), tc.name, cwd, &turn, raw)
			item := turn.Items[1]
			if item.Text != message {
				t.Fatal("source navigation link was changed")
			}
			if len(item.Attachments) != tc.wantAttachments {
				t.Fatalf("got %d attachments, want %d", len(item.Attachments), tc.wantAttachments)
			}
			if tc.wantAttachments == 0 {
				return
			}
			if tc.name != "missing download" && item.Attachments[0].State != "ready" {
				t.Fatal("ordinary file download lost")
			}
			if tc.name == "missing download" && item.Attachments[0].State != "missing" {
				t.Fatal("genuinely missing attachment must retain its state")
			}
		})
	}
}

func TestFileLinkAliasesKeepDownloadableReferences(t *testing.T) {
	cwd := t.TempDir()
	path := filepath.Join(cwd, "report.md")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	p := &Provider{assets: assets.New(t.TempDir())}
	message := "[absolute](<" + filepath.ToSlash(path) + ">) [relative](report.md) [line](report.md:2)"
	raw, _ := json.Marshal(map[string]any{"id": "turn", "items": []any{map[string]any{"id": "a", "type": "agentMessage", "text": message}}})
	turn := normalizeTurn(raw)
	p.attachments(context.Background(), "aliases", cwd, &turn, raw)
	if len(turn.Items[0].Attachments) != 3 {
		t.Fatalf("file aliases lost their download mapping: %+v", turn.Items[0].Attachments)
	}
	if a := turn.Items[0].Attachments[2]; !a.Inline || a.Source != "report.md:2" {
		t.Fatalf("Markdown line reference lost its inline preview: %+v", a)
	}
	for _, a := range turn.Items[0].Attachments {
		if a.State != "ready" {
			t.Fatalf("unreadable alias: %+v", a)
		}
	}
}

func TestCrossProjectDownloadRequiresReportedArtifact(t *testing.T) {
	sessionDir, project := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(project, "report.zip")
	if err := os.WriteFile(artifact, []byte("artifact"), 0600); err != nil {
		t.Fatal(err)
	}
	dirURI := url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(project), "/")}
	link := map[string]any{"id": "answer", "type": "agentMessage", "text": "[Download](<" + filepath.ToSlash(artifact) + ">)"}
	for _, tc := range []struct {
		name, dir, output, status string
		after, user, ready        bool
	}{
		{"owner reported path", dirURI.String(), "Created: " + artifact, "completed", false, false, true},
		{"cwd without path", project, "report.zip", "completed", false, false, false},
		{"filename prefix", project, artifact + ".bak", "completed", false, false, false},
		{"other cwd", sessionDir, artifact, "completed", false, false, false},
		{"failed command", project, artifact, "failed", false, false, false},
		{"later command", project, artifact, "completed", true, false, false},
		{"user link", project, artifact, "completed", false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := link
			if tc.user {
				msg = map[string]any{"id": "answer", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": link["text"].(string)}}}
			}
			command := map[string]any{"id": "command", "type": "commandExecution", "cwd": tc.dir, "status": tc.status, "exitCode": 0, "aggregatedOutput": tc.output}
			items := []any{command, msg}
			if tc.after {
				items = []any{msg, command}
			}
			full := rawJSON(map[string]any{"id": "turn", "items": items})
			// A paged response can contain only the answer.
			visible := normalizeTurn(rawJSON(map[string]any{"id": "turn", "items": []any{msg}}))
			p := &Provider{assets: assets.New(t.TempDir())}
			p.attachments(context.Background(), "thread", sessionDir, &visible, full)
			got := visible.Items[0].Attachments
			if (len(got) == 1 && got[0].State == "ready") != tc.ready {
				t.Fatalf("unexpected attachments: %v", got)
			}
		})
	}
}

func TestCrossProjectEditedMarkdownHistory(t *testing.T) {
	cwd, project := t.TempDir(), t.TempDir()
	if err := os.Mkdir(filepath.Join(project, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(project, "debugging.md")
	sibling := filepath.Join(project, "other.md")
	for _, name := range []string{path, sibling} {
		if err := os.WriteFile(name, []byte("document"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	// Codex can emit /D:/... links while its native edit has a D:\... path.
	dest := "/" + strings.TrimPrefix(filepath.ToSlash(path), "/") + ":65"
	link := map[string]any{"id": "reply", "type": "agentMessage", "text": "[Read](<" + dest + ">)"}
	change := func(status, kind, name, move string) any {
		return map[string]any{"id": "edit", "type": "fileChange", "status": status, "changes": []any{
			map[string]any{"path": name, "kind": map[string]string{"type": kind, "move_path": move}},
		}}
	}
	update := change("completed", "update", path, "")
	for _, tc := range []struct {
		name  string
		items []any
		ready bool
	}{
		{"updated", []any{update, link}, true},
		{"added", []any{change("completed", "add", path, ""), link}, true},
		{"move destination", []any{change("completed", "update", sibling, path), link}, true},
		{"moved away", []any{update, change("completed", "update", path, sibling), link}, false},
		{"deleted", []any{update, change("completed", "delete", path, ""), link}, false},
		{"unrelated", []any{change("completed", "update", sibling, ""), link}, false},
		{"failed", []any{change("failed", "update", path, ""), link}, false},
		{"later edit", []any{link, update}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Only the reply is visible on this historical page.
			visible := normalizeTurn(rawJSON(map[string]any{"id": "turn", "items": []any{link}}))
			raw := rawJSON(map[string]any{"id": "turn", "items": tc.items})
			p := &Provider{assets: assets.New(t.TempDir())}
			p.attachments(t.Context(), "thread", cwd, &visible, raw)
			got := visible.Items[0].Attachments
			if !tc.ready {
				if len(got) != 0 {
					t.Fatalf("unexpected export: %+v", got)
				}
				return
			}
			if len(got) != 1 || got[0].Source != dest || got[0].State != "ready" || !got[0].Inline {
				t.Fatalf("missing Markdown preview: %+v", got)
			}
			value, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "thread"), "attachment.read", assets.Params{ID: got[0].ID})
			if err != nil || value.(assets.Chunk).Data != base64.StdEncoding.EncodeToString([]byte("document")) {
				t.Fatalf("preview read: %v, %v", value, err)
			}
		})
	}
}

func TestVisualizationExportBelongsToAgentAndThread(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "visualizations", "2026", "11", "26", "this-thread")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "prototype.html")
	if err := os.WriteFile(path, []byte("<button>Preview</button>"), 0600); err != nil {
		t.Fatal(err)
	}
	source := filepath.ToSlash(path)
	payload, _ := json.Marshal(map[string]string{"path": source})
	marker := "visualize" + string(payload) + ""
	raw, _ := json.Marshal(map[string]any{"id": "t", "status": "completed", "items": []any{
		map[string]any{"id": "answer", "type": "agentMessage", "text": "Preview\n\n" + marker},
		map[string]any{"id": "quoted", "type": "agentMessage", "text": "```text\n" + marker + "\n```"},
		map[string]any{"id": "user", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": marker}}},
	}})
	p := &Provider{assets: assets.New(t.TempDir())}
	for _, session := range []string{"this-thread", "another-thread"} {
		turn := normalizeTurn(raw)
		p.attachments(t.Context(), session, cwd, &turn, raw)
		for i, item := range turn.Items {
			if i == 0 && session == "this-thread" {
				if len(item.Attachments) != 1 || item.Attachments[0].Kind != "visualization" || item.Attachments[0].State != "ready" || item.Attachments[0].Source != source {
					t.Fatal("missing scoped export", item.Attachments)
				}
			} else if len(item.Attachments) != 0 {
				t.Fatal("unexpected visualization export", session, item.ID)
			}
		}
	}
}

func TestMarkdownImagesInThreadVisualizationSubdirectory(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dateDir := filepath.Join(home, "visualizations", "2026", "11", "18")
	dir := filepath.Join(dateDir, "thread", "illustrations")
	other := filepath.Join(dateDir, "other", "illustrations")
	for _, d := range []string{dir, other} {
		if err := os.MkdirAll(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	var original bytes.Buffer
	if err := png.Encode(&original, image.NewRGBA(image.Rect(0, 0, 24, 16))); err != nil {
		t.Fatal(err)
	}
	var answer strings.Builder
	var sources []string
	for _, name := range []string{"first.png", "second image.png", "third.PNG"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, original.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		url := strings.ReplaceAll(filepath.ToSlash(path), " ", "%20")
		sources = append(sources, url)
		fmt.Fprintf(&answer, "**Caption**\n\n![illustration](%s)\n\n", url)
	}
	foreign := filepath.Join(other, "private.png")
	if err := os.WriteFile(foreign, original.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&answer, "![other](<%s>)\n\n", filepath.ToSlash(foreign))
	if err := os.Symlink(other, filepath.Join(dir, "alias")); err == nil {
		fmt.Fprintf(&answer, "![alias](<%s>)\n\n", filepath.ToSlash(filepath.Join(dir, "alias", "private.png")))
	}
	p := &Provider{assets: assets.New(t.TempDir())}
	raw := rawJSON(map[string]any{"id": "turn", "items": []any{
		map[string]any{"id": "answer", "type": "agentMessage", "text": answer.String()},
		map[string]any{"id": "user", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": answer.String()}}},
	}})
	turn := normalizeTurn(raw)
	p.attachments(t.Context(), "thread", cwd, &turn, raw)
	got := turn.Items[0].Attachments
	if len(got) != len(sources) || len(turn.Items[1].Attachments) != 0 {
		t.Fatalf("unexpected image exports: %v", turn.Items)
	}
	for i, a := range got {
		if a.Source != sources[i] || a.Kind != "image" || !a.Inline || !a.Thumbnail || a.State != "ready" || a.Width != 24 || a.Height != 16 {
			t.Fatalf("image metadata: %+v", a)
		}
		for _, thumbnail := range []bool{true, false} {
			params := assets.Params{ID: a.ID, Thumbnail: thumbnail}
			v, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "thread"), "attachment.read", params)
			if err != nil {
				t.Fatal(err)
			}
			b, err := base64.StdEncoding.DecodeString(v.(assets.Chunk).Data)
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := image.Decode(bytes.NewReader(b)); err != nil || (!thumbnail && !bytes.Equal(b, original.Bytes())) {
				t.Fatal("unreadable image", err)
			}
			if _, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "other"), "attachment.read", params); err == nil {
				t.Fatal("read crossed thread boundary")
			}
		}
	}
}

func TestInlinePicturesOutsideSessionWorkspace(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	album := filepath.Join(home, "Pictures", "ReignHub")
	dir := filepath.Join(album, "generated icons")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 16, 12))); err != nil {
		t.Fatal(err)
	}
	paths := []string{}
	var body strings.Builder
	for _, name := range []string{"01-cat.png", "02-bird.png", "03-fox.png"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, pngBytes.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
		source := strings.ReplaceAll(filepath.ToSlash(path), " ", "%20")
		paths = append(paths, source)
		fmt.Fprintf(&body, "![%s](%s)\n\n", name, source)
	}
	outside := filepath.Join(home, "Pictures", "private.png")
	if err := os.WriteFile(outside, pngBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&body, "![outside](<%s>)\n\n", filepath.ToSlash(outside))
	if err := os.Symlink(outside, filepath.Join(dir, "alias.png")); err == nil {
		fmt.Fprintf(&body, "![symlink](<%s>)\n\n", filepath.ToSlash(filepath.Join(dir, "alias.png")))
	}
	fmt.Fprintf(&body, "[ordinary link](<%s>)\n\n", filepath.ToSlash(filepath.Join(dir, "document.pdf")))
	disguised := filepath.Join(dir, "document.png")
	if err := os.WriteFile(disguised, []byte("private text"), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintf(&body, "![invalid](<%s>)", filepath.ToSlash(disguised))
	raw := rawJSON(map[string]any{"id": "turn", "items": []any{
		map[string]any{"id": "answer", "type": "agentMessage", "text": body.String()},
		map[string]any{"id": "user", "type": "userMessage", "content": []any{map[string]string{"type": "text", "text": body.String()}}},
	}})
	p := &Provider{assets: assets.New(t.TempDir())}
	for range 2 {
		turn := normalizeTurn(raw)
		p.attachments(t.Context(), "thread", cwd, &turn, raw)
		got := turn.Items[0].Attachments
		if len(got) != 4 || len(turn.Items[1].Attachments) != 0 {
			t.Fatalf("unexpected exports: %+v", turn.Items)
		}
		for i, src := range paths {
			a := got[i]
			if a.Source != src || !a.Inline || !a.Thumbnail || a.Kind != "image" || a.State != "ready" {
				t.Fatalf("inline picture %d: %+v", i, a)
			}
			for _, thumb := range []bool{true, false} {
				v, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "thread"), "attachment.read", assets.Params{ID: a.ID, Thumbnail: thumb})
				if err != nil {
					t.Fatal(err)
				}
				data, err := base64.StdEncoding.DecodeString(v.(assets.Chunk).Data)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := image.Decode(bytes.NewReader(data)); err != nil || !thumb && !bytes.Equal(data, pngBytes.Bytes()) {
					t.Fatal("image bytes not readable", err)
				}
			}
			if _, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "other"), "attachment.read", assets.Params{ID: a.ID}); err == nil {
				t.Fatal("image readable from a different session")
			}
		}
		if got[3].State != "unavailable" {
			t.Fatal("non-image bytes accepted", got[3])
		}
		if _, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "thread"), "attachment.read", assets.Params{ID: got[3].ID}); err == nil {
			t.Fatal("non-image bytes registered")
		}
	}
}

func TestInlinePictureRootRejectsRedirectedAlbum(t *testing.T) {
	home := t.TempDir()
	root := filepath.Join(home, "Pictures", "ReignHub")
	if err := os.MkdirAll(filepath.Dir(root), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), root); err != nil {
		t.Skip("symlink unavailable", err)
	}
	if pictureOutputRoot(home, filepath.Join(root, "private.png")) != "" {
		t.Fatal("redirected output directory authorized")
	}
}

func TestHistoryRestoresViewedTempImage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "screenshot.png")
	unviewed := filepath.Join(dir, "other.png")
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 20, 12))); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, unviewed} {
		if err := os.WriteFile(p, picture.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	message := fmt.Sprintf("![screen](<%s>)\n\n![other](<%s>)", filepath.ToSlash(path), filepath.ToSlash(unviewed))
	answer := map[string]any{"id": "reply", "type": "agentMessage", "text": message}
	view := map[string]any{"id": "view", "type": "imageView", "path": path}
	raw := func(items ...any) json.RawMessage {
		return rawJSON(map[string]any{"id": "turn", "items": items})
	}
	p := &Provider{assets: assets.New(t.TempDir())}
	cwd := t.TempDir()
	// The visible history page contains only the reply.
	history := func(items ...any) []provider.Attachment {
		turn := normalizeTurn(raw(answer))
		p.attachments(t.Context(), "thread", cwd, &turn, raw(items...))
		return turn.Items[0].Attachments
	}
	if got := history(answer, view); len(got) != 0 {
		t.Fatal("a later view authorized an earlier link", got)
	}
	for i := range 2 {
		got := history(view, answer)
		if len(got) != 1 || got[0].State != "ready" || !got[0].Thumbnail || !got[0].Inline || got[0].Source != filepath.ToSlash(path) {
			t.Fatal("history image", got)
		}
		if i == 0 {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		for _, thumb := range []bool{false, true} {
			params := assets.Params{ID: got[0].ID, Thumbnail: thumb}
			v, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "thread"), "attachment.read", params)
			if err != nil {
				t.Fatal(err)
			}
			b, err := base64.StdEncoding.DecodeString(v.(assets.Chunk).Data)
			if err != nil || !thumb && !bytes.Equal(b, picture.Bytes()) {
				t.Fatal("archived image differs", err)
			}
			if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
				t.Fatal(err)
			}
			if _, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "other"), "attachment.read", params); err == nil {
				t.Fatal("image crossed session boundary")
			}
		}
	}
}

func TestLinkedArtifactScreenshotInReplyOnlyPage(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	t.Setenv("CODEX_HOME", home)
	dir := filepath.Join(home, "artifacts", "preview")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewRGBA(image.Rect(0, 0, 20, 12))); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "task-list.png")
	other := filepath.Join(dir, "other.png")
	for _, path := range []string{file, other} {
		if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
			t.Fatal(err)
		}
	}
	src := filepath.ToSlash(file)
	answer := map[string]any{"id": "reply", "type": "agentMessage", "text": fmt.Sprintf("[View list](<%s>)\n\n[Unreported](<%s>)", src, filepath.ToSlash(other))}
	cmd := map[string]any{"id": "tool", "type": "commandExecution", "cwd": cwd, "status": "completed", "aggregatedOutput": src + "\n"}
	raw := func(items ...any) json.RawMessage { return rawJSON(map[string]any{"id": "t", "items": items}) }
	p := &Provider{assets: assets.New(t.TempDir())}
	read := func(items ...any) []provider.Attachment {
		turn := normalizeTurn(raw(answer))
		p.attachments(t.Context(), "session", cwd, &turn, raw(items...))
		return turn.Items[0].Attachments
	}
	if got := read(answer, cmd); len(got) != 0 {
		t.Fatal("later output authorized earlier links", got)
	}
	for i := range 2 {
		got := read(cmd, answer)
		if len(got) != 1 || got[0].Inline || !got[0].Thumbnail || got[0].State != "ready" || got[0].Source != src {
			t.Fatal("linked image", got)
		}
		if i == 0 {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		for _, thumb := range []bool{false, true} {
			v, err := p.assets.Handle(t.Context(), assets.Scope(p.providerID(), "session"), "attachment.read", assets.Params{ID: got[0].ID, Thumbnail: thumb})
			if err != nil {
				t.Fatal(err)
			}
			b, err := base64.StdEncoding.DecodeString(v.(assets.Chunk).Data)
			if err != nil || !thumb && !bytes.Equal(b, data.Bytes()) {
				t.Fatal("image bytes", err)
			}
			if _, _, err := image.Decode(bytes.NewReader(b)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestResolveUnarchivedMessageLinkFromItsTurn(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CODEX_HOME", root)
	dir := filepath.Join(root, "artifacts", "album")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "first.png")
	var pngBytes bytes.Buffer
	if err := png.Encode(&pngBytes, image.NewRGBA(image.Rect(0, 0, 30, 20))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img, pngBytes.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	src := filepath.ToSlash(img)
	cwd := t.TempDir()
	p := &Provider{assets: assets.New(t.TempDir())}
	var reads atomic.Int32
	backendFixture(t, p, func(m rpc.Message) (any, *rpc.Error) {
		params := decodeObject(m.Params)
		if params["threadId"] != "session" {
			t.Error("wrong session")
			return nil, nil
		}
		switch m.Method {
		case "thread/read":
			return map[string]any{"thread": map[string]any{"id": "session", "cwd": cwd}}, nil
		case "thread/items/list":
			reads.Add(1)
			if params["turnId"] != "earlier" || params["sortDirection"] != "asc" {
				t.Error("unscoped item read")
			}
			var row map[string]any
			cursor := ""
			if params["cursor"] == nil {
				row = map[string]any{"id": "tool", "type": "commandExecution", "cwd": cwd, "status": "completed", "exitCode": 0, "aggregatedOutput": src}
				cursor = "next"
			} else {
				row = map[string]any{"id": "answer", "type": "agentMessage", "text": "[截图](<" + src + ">)"}
			}
			return map[string]any{"data": []any{map[string]any{"turnId": "earlier", "item": row}}, "nextCursor": cursor}, nil
		}
		t.Error("unexpected native request", m.Method)
		return nil, nil
	})
	resolve := func(item, source string) *provider.Attachment {
		a, err := p.ResolveMessageLink(context.Background(), "session", "earlier", item, source)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if a := resolve("answer", src); a == nil || a.Source != src || a.SHA256 != assets.Hash(pngBytes.Bytes()) || reads.Load() != 2 {
		t.Fatal("image was not exported from the original turn")
	}
	if err := os.Remove(img); err != nil {
		t.Fatal(err)
	}
	if a := resolve("answer", src); a == nil || a.State != "ready" || reads.Load() != 2 {
		t.Fatal("archived image should survive source removal without another history read")
	}
	if resolve("tool", src) != nil || resolve("answer", src+".png") != nil {
		t.Fatal("unrelated references matched the export")
	}
}
