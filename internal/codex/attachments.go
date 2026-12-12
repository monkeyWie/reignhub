package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/monkeyWie/reignhub/internal/assets"
	"github.com/monkeyWie/reignhub/internal/provider"
	"github.com/monkeyWie/reignhub/internal/workspace"
	"github.com/monkeyWie/reignhub/pkg/filelink"
	"github.com/monkeyWie/reignhub/pkg/messagecontent"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

var fileMention = regexp.MustCompile(`(?m)^## [^\n]+?: (.+)$`)

func (p *Provider) providerID() string {
	return "codex-app"
}

func (p *Provider) attachments(ctx context.Context, session, cwd string, turn *provider.Turn, raw json.RawMessage) {
	var native struct {
		Items []struct {
			ID, Type, SavedPath, Path, Cwd, Status, AggregatedOutput string
			ExitCode                                                 *int
			Content, Input                                           json.RawMessage
			Changes                                                  []struct {
				Path string
				Kind nativeChangeKind
			}
		}
	}
	if json.Unmarshal(raw, &native) != nil {
		return
	}
	byID := map[string]int{}
	for i := range turn.Items {
		byID[turn.Items[i].ID] = i
	}
	scope := assets.Scope(p.providerID(), session)
	home, _ := os.UserHomeDir()
	codexHome := codexProjectHome()
	// Successful commands can run in another project during this turn. Keep
	// their owner-reported cwd and output local, even when paging hides the tool row.
	type execution struct{ dir, output string }
	var executions []execution
	edited := map[string]bool{}
	viewed := map[string]bool{}
	for _, n := range native.Items {
		// Native tool evidence may be outside the controller's visible page.
		if n.Type == "fileChange" && n.Status == "completed" {
			for _, change := range n.Changes {
				path := editPath(cwd, change.Path)
				switch change.Kind.Type {
				case "update", "add":
					if change.Kind.Move != "" {
						delete(edited, path)
						path = editPath(cwd, change.Kind.Move)
					}
					if path != "" {
						edited[path] = true
					}
				case "delete":
					delete(edited, path)
				}
			}
		}
		if n.Type == "imageView" && (n.Status == "" || n.Status == "completed") && filepath.IsAbs(n.Path) {
			viewed[filepath.Clean(n.Path)] = true
		}
		if n.Type == "commandExecution" && n.Status == "completed" && (n.ExitCode == nil || *n.ExitCode == 0) && n.AggregatedOutput != "" {
			dir, _ := filelink.Path(n.Cwd)
			if filepath.IsAbs(dir) {
				executions = append(executions, execution{dir, filepath.ToSlash(n.AggregatedOutput)})
			}
		}
		idx, ok := byID[n.ID]
		if !ok {
			continue
		}
		item := &turn.Items[idx]
		add := func(ref, source string, inline bool) {
			if ctx.Err() != nil || len(item.Attachments) >= 32 {
				return
			}
			if strings.HasPrefix(source, "file://") {
				if u, e := url.Parse(source); e == nil && (u.Host == "" || u.Host == "localhost") {
					source = u.Path
				}
			}
			item.Attachments = append(item.Attachments, p.assets.Import(ctx, scope, turn.ID+"/"+n.ID+"/"+ref, source, inline))
		}
		if n.Type == "userMessage" || n.Type == "steeringUserMessage" {
			if n.Type == "steeringUserMessage" {
				n.Content = n.Input
			}
			var contents []struct{ Type, Text, Path, URL, FileID string }
			if json.Unmarshal(n.Content, &contents) != nil {
				continue
			}
			var body strings.Builder
			for i, content := range contents {
				switch content.Type {
				case "text":
					if content.Text != "" {
						body.WriteString(content.Text)
						body.WriteByte('\n')
					}
				case "localImage":
					if content.Path != "" {
						add(fmt.Sprintf("input-%d", i), content.Path, false)
					}
				case "image":
					if strings.HasPrefix(content.URL, "data:image/") {
						add(fmt.Sprintf("input-%d", i), content.URL, false)
					} else {
						// Remote opaque file IDs have no local bytes to export.
						item.Attachments = append(item.Attachments, provider.Attachment{ID: "external-" + n.ID + fmt.Sprint(i), Name: "图片", Kind: "image", State: "unavailable"})
					}
				}
			}
			item.Text = body.String()
			// Desktop attachments can be represented in the recorded text preamble
			// rather than a native localImage input. Only recognize that exact envelope.
			if header, _, ok := strings.Cut(strings.TrimLeft(item.Text, "\r\n "), "## My request:"); ok && strings.HasPrefix(header, "# Files mentioned by the user:") {
				for i, entry := range fileMention.FindAllStringSubmatch(header, 32) {
					path := strings.TrimSpace(entry[1])
					if !filepath.IsAbs(path) {
						continue
					}
					duplicate := false
					for _, a := range item.Attachments {
						if a.Source == path {
							duplicate = true
							break
						}
					}
					if !duplicate {
						add(fmt.Sprintf("mentioned-%d", i), path, false)
					}
				}
			}
		}
		if n.Type == "imageGeneration" && n.SavedPath != "" {
			add("generated", n.SavedPath, false)
			item.Role, item.Text = "assistant", ""
		}
		if (item.Role != "assistant" && item.Role != "user") || len(item.Text) > 1<<20 {
			continue
		}
		if n.Type == "agentMessage" && item.Role == "assistant" {
			seen := map[string]bool{}
			for _, ref := range messagecontent.Visualizations(item.Text) {
				if len(item.Attachments) >= 32 || ctx.Err() != nil {
					break
				}
				if seen[ref.Path] {
					continue
				}
				seen[ref.Path] = true
				root := visualizationRoot(session, cwd, ref.Path)
				if root == "" {
					continue
				}
				a := p.assets.ImportFile(ctx, scope, turn.ID+"/"+n.ID+"/visualize/"+ref.Path, ref.Path, root, true)
				a.Kind = "visualization"
				item.Attachments = append(item.Attachments, a)
			}
		}
		root := goldmark.DefaultParser().Parse(text.NewReader([]byte(item.Text)))
		_ = ast.Walk(root, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
			if !entering {
				return ast.WalkContinue, nil
			}
			var source string
			inline := false
			switch link := node.(type) {
			case *ast.Image:
				source, inline = string(link.Destination), true
			case *ast.Link:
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
			path := filelink.Resolve(source, cwd)
			if path == "" {
				return ast.WalkContinue, nil
			}
			rootDir := cwd
			pictureExport, snapshot := false, false
			assistantImage := n.Type == "agentMessage" && filelink.IsRasterImage(path)
			threadRoot, artifact := visualizationThreadRoot(session, path)
			switch {
			case artifact && threadRoot == "":
				return ast.WalkContinue, nil
			case artifact && assistantImage:
				rootDir = threadRoot
			case !beneath(cwd, path):
				rootDir = p.assets.Root
				if !beneath(rootDir, path) {
					rootDir = ""
					if assistantImage {
						rootDir = pictureOutputRoot(home, path)
						pictureExport = rootDir != ""
					}
					if rootDir == "" && n.Type == "agentMessage" {
						for _, run := range executions {
							if reportedArtifact(run.output, filepath.ToSlash(path)) && beneath(run.dir, path) && workspace.GitCommonDir(run.dir) != "" {
								rootDir = run.dir
								break
							}
						}
					}
				}
			}
			// Codex artifact albums can be shared by multiple threads. Bind each
			// referenced picture to an earlier tool result in this turn.
			if rootDir == "" && assistantImage && filepath.IsAbs(codexHome) {
				rel, err := filepath.Rel(filepath.Join(codexHome, "artifacts"), path)
				if err == nil && rel != "." && filepath.IsLocal(rel) {
					snapshot = viewed[path]
					for _, run := range executions {
						if reportedArtifact(run.output, filepath.ToSlash(path)) {
							snapshot = true
							break
						}
					}
					if snapshot {
						rootDir = codexHome
					}
				}
			}
			changedFile := false
			if rootDir == "" && n.Type == "agentMessage" && edited[path] {
				rootDir = workspace.GitCheckoutRoot(filepath.Dir(path))
				changedFile = rootDir != ""
			}
			if rootDir == "" && assistantImage && viewed[path] {
				rootDir = viewedTempRoot(path)
				snapshot = rootDir != ""
			}
			if rootDir == "" {
				return ast.WalkContinue, nil
			}
			for _, a := range item.Attachments {
				if a.Source == source {
					return ast.WalkContinue, nil
				}
			}
			ref := messageLinkRef(turn.ID, n.ID, source)
			var a provider.Attachment
			if changedFile {
				a = p.assets.ImportChangedFile(ctx, scope, ref, path, rootDir, inline)
			} else if snapshot {
				a = p.assets.SnapshotRasterFile(ctx, scope, ref, path, rootDir, inline)
			} else if pictureExport {
				a = p.assets.ImportRasterFile(ctx, scope, ref, path, rootDir, inline)
			} else {
				a = p.assets.ImportFile(ctx, scope, ref, path, rootDir, inline)
			}
			a.Source = source
			item.Attachments = append(item.Attachments, a)
			if len(item.Attachments) >= 32 {
				return ast.WalkStop, nil
			}
			return ast.WalkContinue, nil
		})
	}
}

// Native change paths are filenames, so literal percent and fragment characters survive.
func editPath(cwd, name string) string {
	if filepath.IsAbs(name) {
		return filepath.Clean(name)
	}
	if filepath.IsAbs(cwd) && filepath.IsLocal(name) {
		return filepath.Join(cwd, name)
	}
	return ""
}

// A native imageView authorizes only its named temporary image. Accept the
// host's per-user temp directory and the system /tmp where it is absolute.
func viewedTempRoot(path string) string {
	for _, dir := range []string{os.TempDir(), "/tmp"} {
		if !filepath.IsAbs(dir) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || filepath.Dir(resolved) == resolved {
			continue
		}
		for _, root := range []string{dir, resolved} {
			rel, err := filepath.Rel(root, path)
			if err == nil && rel != "." && filepath.IsLocal(rel) {
				return root
			}
		}
	}
	return ""
}

// Only the application's picture output directory is shared for inline images.
// Anchor it to the host user's home so a redirected album cannot widen access.
func pictureOutputRoot(home, path string) string {
	if !filepath.IsAbs(home) {
		return ""
	}
	album := filepath.Join("Pictures", "ReignHub")
	root := filepath.Join(home, album)
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == "." || !filepath.IsLocal(rel) {
		return ""
	}
	resolvedHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return ""
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil || resolvedRoot != filepath.Join(resolvedHome, album) || !beneath(root, path) {
		return ""
	}
	return root
}

// A reference may name a workspace artifact or Codex's dated directory for
// this thread. A different thread may use the same filename on the same host.
func visualizationRoot(session, cwd, path string) string {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !strings.EqualFold(filepath.Ext(path), ".html") {
		return ""
	}
	if root, artifact := visualizationThreadRoot(session, path); artifact {
		return root
	}
	if beneath(cwd, path) {
		return cwd
	}
	return ""
}

// The dated thread directory is the export boundary, including for references
// to files in subdirectories. Recognize the namespace even for rejected paths
// so a broader workspace or command directory cannot grant cross-thread access.
func visualizationThreadRoot(session, path string) (string, bool) {
	base := filepath.Join(codexProjectHome(), "visualizations")
	rel, err := filepath.Rel(base, path)
	if err != nil || !filepath.IsLocal(rel) {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 5 || parts[3] != session {
		return "", true
	}
	if _, err := time.Parse("2006/01/02", strings.Join(parts[:3], "/")); err != nil {
		return "", true
	}
	thread := filepath.Join(parts[:4]...)
	root := filepath.Join(base, thread)
	canonical, err := filepath.EvalSymlinks(base)
	resolved, resolveErr := filepath.EvalSymlinks(root)
	if err != nil || resolveErr != nil || resolved != filepath.Join(canonical, thread) || !beneath(root, path) {
		return "", true
	}
	return root, true
}

// Match the whole reported owner path, including its extension. A similarly
// named file elsewhere in the checkout does not identify this artifact.
func reportedArtifact(output, path string) bool {
	for {
		before, after, found := strings.Cut(output, path)
		if !found {
			return false
		}
		boundary := func(c byte) bool { return c <= ' ' || strings.ContainsRune("\"'`()[]<>{},;=", rune(c)) }
		if (before == "" || boundary(before[len(before)-1])) && (after == "" || boundary(after[0])) {
			return true
		}
		output = after
	}
}

func beneath(root, path string) bool {
	if root == "" {
		return false
	}
	root, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return false
	}
	// Also check resolved targets when present, so a workspace symlink cannot
	// turn a Markdown attachment link into an arbitrary file export.
	resolved, e := filepath.EvalSymlinks(path)
	if e != nil {
		return true
	}
	resolvedRoot, e := filepath.EvalSymlinks(root)
	if e != nil {
		return false
	}
	rel, e = filepath.Rel(resolvedRoot, resolved)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))
}

func (p *Provider) attachmentInput(session, message string, ids []string) ([]any, error) {
	if len(ids) > 16 {
		return nil, fmt.Errorf("每条消息最多 16 个附件")
	}
	input := []any{}
	if strings.TrimSpace(message) != "" {
		input = append(input, map[string]string{"type": "text", "text": message})
	}
	files := []string{}
	for _, id := range ids {
		meta, path, e := p.assets.Input(assets.Scope(p.providerID(), session), id)
		if e != nil {
			return nil, e
		}
		if meta.Kind == "image" {
			input = append(input, map[string]string{"type": "localImage", "path": path})
		} else {
			// Codex has native image input; ordinary files are local references
			// that the Agent can read with its normal filesystem tools.
			files = append(files, fmt.Sprintf("- [%s](<%s>)", strings.ReplaceAll(meta.Name, "]", "\\]"), filepath.ToSlash(path)))
		}
	}
	if len(files) > 0 {
		input = append(input, map[string]string{"type": "text", "text": "\nReignHub 上传的附件（已保存在本机，可按需读取）：\n" + strings.Join(files, "\n")})
	}
	if len(input) == 0 {
		return nil, fmt.Errorf("消息不能为空")
	}
	return input, nil
}

func (p *Provider) SendAttachments(ctx context.Context, session, message, model string, ids []string) error {
	input, e := p.attachmentInput(session, message, ids)
	if e != nil {
		return e
	}
	return p.sendInput(ctx, session, input, model)
}
func (p *Provider) SteerAttachments(ctx context.Context, session, turn, message string, ids []string) error {
	input, e := p.attachmentInput(session, message, ids)
	if e != nil {
		return e
	}
	return p.steerInput(ctx, session, turn, input)
}
