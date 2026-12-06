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
	"testing"

	"github.com/monkeyWie/reignhub/internal/assets"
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
	readme := filepath.Join(cwd, "README.md")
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
		{"relative line", "README.md:3", 0},
		{"absolute line", readme + ":3", 0},
		{"line and column", readme + ":3:5", 0},
		{"file URL line", readmeURL.String() + ":3", 0},
		{"line anchor", "README.md#L3", 0},
		{"line range", "README.md#L3-L8", 0},
		{"line column range", "README.md#L3C2-L8C5", 0},
		{"download", "README.md", 1},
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
	if len(turn.Items[0].Attachments) != 2 {
		t.Fatalf("file aliases lost their download mapping: %+v", turn.Items[0].Attachments)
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
