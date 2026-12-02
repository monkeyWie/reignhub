package messagecontent

import (
	"encoding/json"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const VisualizationPrefix = "visualize"
const MaxVisualizationBytes = 1 << 20

type Visualization struct {
	Path       string
	Title      string
	Wide       bool
	Start, End int
}

// Codex emits a standalone reference line. Limit recognition to top-level
// Markdown paragraphs so quoted examples, code blocks and user input stay text.
func Visualizations(source string) []Visualization {
	if !strings.Contains(source, VisualizationPrefix) || len(source) > MaxVisualizationBytes {
		return nil
	}
	data := []byte(source)
	doc := goldmark.DefaultParser().Parse(text.NewReader(data))
	var out []Visualization
	for node := doc.FirstChild(); node != nil && len(out) < 32; node = node.NextSibling() {
		p, ok := node.(*ast.Paragraph)
		if !ok {
			continue
		}
		for i := 0; i < p.Lines().Len() && len(out) < 32; i++ {
			line := p.Lines().At(i)
			raw := strings.TrimSpace(string(line.Value(data)))
			payload, ok := strings.CutPrefix(raw, VisualizationPrefix)
			if !ok {
				continue
			}
			payload, ok = strings.CutSuffix(payload, "")
			var ref struct{ Path, Title, Mode string }
			if !ok || len(payload) > 8192 || json.Unmarshal([]byte(payload), &ref) != nil || ref.Path == "" || strings.ContainsAny(ref.Path, "\r\n\x00") {
				continue
			}
			out = append(out, Visualization{Path: ref.Path, Title: ref.Title, Wide: ref.Mode == "wide", Start: line.Start, End: line.Start + len(strings.TrimRight(string(line.Value(data)), "\r\n"))})
		}
	}
	return out
}
