package messagecontent

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const browserPrefix = "::browser-complete{"

var (
	directiveName      = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)
	directiveAttribute = regexp.MustCompile(`^([\w-]+)[ \t]*=[ \t]*(?:"((?:[^"\\]|\\.)*)"|'((?:[^'\\]|\\.)*)'|([^\s{}"']+))`)
	unescapeAttribute  = strings.NewReplacer(`\"`, `"`, `\\`, `\`)
)

func attributes(s string) map[string]string {
	s, ok := strings.CutSuffix(s, "}")
	if !ok || len(s) > 16384 {
		return nil
	}
	out := map[string]string{}
	for s = strings.TrimSpace(s); s != ""; s = strings.TrimLeft(s, " \t") {
		m := directiveAttribute.FindStringSubmatch(s)
		if m == nil {
			return nil
		}
		out[m[1]] = strings.TrimSpace(unescapeAttribute.Replace(m[2] + m[3] + m[4]))
		s = s[len(m[0]):]
		if s != "" && s[0] != ' ' && s[0] != '\t' {
			return nil
		}
	}
	return out
}

// BrowserCompletion is a process boundary only in standalone commentary.
// Leave the transcript untouched so subsequent text deltas keep their offsets.
func BrowserCompletion(source string, streaming bool) bool {
	s := strings.TrimRight(source, " \t\r\n")
	if s == "" || s[0] != ':' || strings.ContainsAny(s, "\r\n") {
		return false
	}
	rest, found := strings.CutPrefix(s, browserPrefix)
	if !found {
		return streaming && strings.HasPrefix(browserPrefix, s)
	}
	return streaming && !strings.HasSuffix(rest, "}") || attributes(rest) != nil
}

// Ignore the envelope only when it surrounds the whole reply. A fragment of a
// closing tag at the live edge must not appear while its suffix is in flight.
func unwrapAssistant(source string, streaming bool) string {
	const open, close = "<proposed_plan>", "</proposed_plan>"
	first, body, multiline := strings.Cut(source, "\n")
	if streaming && !multiline && strings.HasPrefix(open, source) {
		return ""
	}
	switch strings.TrimRight(first, " \t\r") {
	case "::codex-realtime-inline{}":
		return body
	case open:
		plan := strings.TrimRight(body, " \t\r\n")
		last := strings.LastIndexByte(plan, '\n') + 1
		if plan[last:] == close || streaming && strings.HasPrefix(close, plan[last:]) {
			return strings.TrimRight(plan[:last], "\r\n")
		}
		if streaming {
			return body
		}
	}
	return source
}

// AssistantText projects assistant Markdown for reading, copying and navigation.
// Only standalone directives in prose have special meaning. Never interpret a
// directive as an instruction to execute or as permission to open a resource.
func AssistantText(source string, streaming bool) string {
	if strings.HasPrefix(source, "<") || strings.HasPrefix(source, "::") {
		source = unwrapAssistant(source, streaming)
	}
	if !strings.Contains(source, "::") && !strings.Contains(source, ":codex-") && !(streaming && strings.Contains(source, "")) {
		return source
	}
	data := []byte(source)
	doc := goldmark.DefaultParser().Parse(text.NewReader(data))
	var out strings.Builder
	end := 0
	for block := doc.FirstChild(); block != nil; block = block.NextSibling() {
		if _, ok := block.(*ast.Paragraph); !ok {
			continue
		}
		for child := block.FirstChild(); child != nil; child = child.NextSibling() {
			t, ok := child.(*ast.Text)
			if !ok || t.Segment.Start < end {
				continue
			}
			start := t.Segment.Start
			if source[start] != ':' && !strings.HasPrefix(source[start:], "") {
				continue
			}
			lineStart := strings.LastIndexByte(source[:start], '\n') + 1
			if strings.TrimSpace(source[lineStart:start]) != "" {
				continue
			}
			line, _, terminated := strings.Cut(source[start:], "\n")
			replacement, ok := displayDirective(strings.TrimRight(line, " \t\r"), streaming && !terminated)
			if !ok {
				continue
			}
			out.WriteString(source[end:start])
			out.WriteString(replacement)
			end = start + len(strings.TrimSuffix(line, "\r"))
		}
	}
	if end == 0 {
		return source
	}
	out.WriteString(source[end:])
	return out.String()
}

func displayDirective(line string, partial bool) (string, bool) {
	if partial && (strings.HasPrefix(VisualizationPrefix, line) || strings.HasPrefix(":codex-", line) || strings.HasPrefix(line, "::") && directiveName.MatchString(line[2:])) {
		return "", true
	}
	if strings.HasPrefix(line, VisualizationPrefix) {
		// A complete marker is consumed by the inline WebView renderer.
		return "", partial && !strings.HasSuffix(line, "")
	}
	raw, block := strings.CutPrefix(line, "::")
	if !block {
		raw = strings.TrimPrefix(line, ":")
	}
	name, rest, ok := strings.Cut(raw, "{")
	if !ok || !directiveName.MatchString(name) || !block && !strings.HasPrefix(name, "codex-") {
		return "", false
	}
	if partial && !strings.HasSuffix(rest, "}") {
		return "", true
	}
	fields := attributes(rest)
	if fields == nil {
		return "", false
	}
	switch name {
	case "codex-file-citation":
		base := basename(fields["path"])
		return citationCodeSpan(base), base != ""
	case "codex-resource":
		if base := basename(fields["path"]); base != "" {
			return citationCodeSpan(base), true
		}
	case "codex-annotation":
		index := fields["index"]
		return citationCodeSpan("#" + index), index != ""
	case "codex-realtime-inline":
		return "", true
	}
	if !block && name != "codex-resource" {
		return "", false
	}
	// Render the human-facing fields of inbox items, reviews and other
	// notices. Never interpolate arbitrary attributes into Markdown links.
	var lines []string
	title := fields["title"]
	if title == "" {
		title = fields["name"]
	}
	if title != "" {
		lines = append(lines, "**"+literal(title)+"**")
	}
	if name == "code-comment" && fields["file"] != "" {
		path := basename(fields["file"])
		if line := fields["start"]; line != "" {
			path += ":" + line
		}
		lines = append(lines, citationCodeSpan(path))
	}
	for _, key := range []string{"summary", "body", "description", "message"} {
		if value := fields[key]; value != "" {
			lines = append(lines, literal(value))
			break
		}
	}
	if len(lines) == 0 {
		// An unfamiliar action is a label only. Neither echo its private
		// arguments nor claim that it ran successfully.
		return citationCodeSpan(strings.NewReplacer("-", " ", "_", " ").Replace(name)), true
	}
	return strings.Join(lines, "  \n"), true
}

func literal(s string) string {
	var out strings.Builder
	for _, r := range s {
		if strings.ContainsRune("\\\x60*_~![]<>()#|", r) {
			out.WriteByte('\\')
		}
		out.WriteRune(r)
	}
	return out.String()
}

func basename(path string) string {
	return path[strings.LastIndexAny(path, `/\`)+1:]
}

func citationCodeSpan(name string) string {
	longest, run := 0, 0
	for _, r := range name {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	if longest == 0 {
		return "`" + name + "`"
	}
	fence := strings.Repeat("`", longest+1)
	return fence + " " + name + " " + fence
}
