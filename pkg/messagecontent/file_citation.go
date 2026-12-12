package messagecontent

import (
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

const fileCitationPrefix = ":codex-file-citation{"

var citationAttribute = regexp.MustCompile(`^([\w-]+)[ \t]*=[ \t]*"((?:[^"\\]|\\.)*)"`)

// FileCitationText formats standalone Codex file citations as filenames in
// the reply's Markdown. Only rewrite prose, leaving literal examples intact.
func FileCitationText(source string, streaming bool) string {
	if !strings.Contains(source, fileCitationPrefix) {
		return source
	}
	data := []byte(source)
	doc := goldmark.DefaultParser().Parse(text.NewReader(data))
	var out strings.Builder
	var end int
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
			if source[start] != ':' {
				continue
			}
			line, _, terminated := strings.Cut(source[start:], "\n")
			directive := strings.TrimRight(line, " \t\r")
			if strings.HasPrefix(directive, "::") {
				directive = directive[1:]
			}
			attrs, found := strings.CutPrefix(directive, fileCitationPrefix)
			if !found {
				continue
			}
			lineStart := strings.LastIndexByte(source[:start], '\n') + 1
			if strings.TrimSpace(source[lineStart:start]) != "" {
				continue
			}
			name := citationFilename(attrs)
			if name == "" && !(streaming && !terminated && !strings.HasSuffix(attrs, "}")) {
				continue
			}
			out.WriteString(source[end:start])
			if name != "" {
				// A code span keeps punctuation in the filename literal.
				out.WriteString(citationCodeSpan(name))
			}
			end = start + len(strings.TrimSuffix(line, "\r"))
		}
	}
	if end == 0 {
		return source
	}
	out.WriteString(source[end:])
	return out.String()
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

func citationFilename(attrs string) string {
	attrs, ok := strings.CutSuffix(attrs, "}")
	if !ok {
		return ""
	}
	var path string
	for attrs = strings.TrimSpace(attrs); attrs != ""; attrs = strings.TrimLeft(attrs, " \t") {
		match := citationAttribute.FindStringSubmatch(attrs)
		if match == nil {
			return ""
		}
		if match[1] == "path" {
			path = match[2]
		}
		attrs = attrs[len(match[0]):]
		if attrs != "" && attrs[0] != ' ' && attrs[0] != '\t' {
			return ""
		}
	}
	path = strings.NewReplacer(`\"`, `"`, `\\`, `\`).Replace(path)
	return path[strings.LastIndexAny(path, `/\`)+1:]
}
