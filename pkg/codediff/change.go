// Package codediff normalizes file changes explicitly reported by an Agent.
package codediff

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/pmezard/go-difflib/difflib"
)

const MaxPatchBytes = 192 << 10

// File carries unified hunks without file headers. A missing comparison is
// distinct from a verified empty file or a rename with no changed lines.
type File struct {
	Path        string `json:"path"`
	From        string `json:"from,omitempty"`
	Hunks       string `json:"hunks,omitempty"`
	Added       int    `json:"added,omitempty"`
	Deleted     int    `json:"deleted,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

// ValidPath accepts paths that can be represented in a unified patch header.
func ValidPath(path string) bool {
	return path != "" && len(path) <= 4096 && !strings.ContainsAny(path, "\r\n\t\x00") && utf8.ValidString(path)
}

// Unified accepts a native hunk body or a single unified file patch.
func Unified(path, raw string) File {
	f := File{Path: path, Unavailable: true}
	if !ValidPath(path) || len(raw) > MaxPatchBytes || strings.ContainsRune(raw, 0) || !utf8.ValidString(raw) {
		return f
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(raw, "@@ ") {
		pos := strings.Index(raw, "\n@@ ")
		if pos < 0 {
			return f
		}
		raw = raw[pos+1:]
	}
	var added, deleted, oldLeft, newLeft int
	for line := range strings.SplitSeq(strings.TrimSuffix(raw, "\n"), "\n") {
		if strings.HasPrefix(line, "\\ ") {
			continue
		}
		if oldLeft == 0 && newLeft == 0 {
			header, _, ok := strings.Cut(strings.TrimPrefix(line, "@@ "), " @@")
			fields := strings.Fields(header)
			if !ok || !strings.HasPrefix(line, "@@ ") || len(fields) != 2 {
				return f
			}
			oldLeft, ok = rangeCount(fields[0], '-')
			if !ok {
				return f
			}
			newLeft, ok = rangeCount(fields[1], '+')
			if !ok {
				return f
			}
			continue
		}
		if len(line) == 0 {
			return f
		}
		switch line[0] {
		case ' ':
			oldLeft--
			newLeft--
		case '+':
			newLeft--
			added++
		case '-':
			oldLeft--
			deleted++
		default:
			return f
		}
		if oldLeft < 0 || newLeft < 0 {
			return f
		}
	}
	if oldLeft != 0 || newLeft != 0 {
		return f
	}
	return File{Path: path, Hunks: strings.TrimSuffix(raw, "\n") + "\n", Added: added, Deleted: deleted}
}

func rangeCount(field string, sign byte) (int, bool) {
	if len(field) < 2 || field[0] != sign {
		return 0, false
	}
	start, count, ok := strings.Cut(field[1:], ",")
	n, err := strconv.ParseUint(start, 10, 31)
	if err != nil {
		return 0, false
	}
	if !ok {
		return 1, n > 0
	}
	k, err := strconv.ParseUint(count, 10, 31)
	return int(k), err == nil
}

func contentLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.SplitAfter(s, "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// Compare receives file contents from a typed edit, including empty files.
func Compare(path, old, newText string) File {
	unavailable := File{Path: path, Unavailable: true}
	if !ValidPath(path) || len(old)+len(newText) > MaxPatchBytes || strings.ContainsRune(old, 0) || strings.ContainsRune(newText, 0) {
		return unavailable
	}
	if old == newText {
		return File{Path: path}
	}
	a, b := contentLines(old), contentLines(newText)
	// Keep three lines of shared context on either side. Comparing a small
	// change in a large file then costs about as much as the change itself.
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	offset := max(0, prefix-3)
	a, b = a[offset:], b[offset:]
	suffix := 0
	for suffix < len(a) && suffix < len(b) && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	skip := max(0, suffix-3)
	a, b = a[:len(a)-skip], b[:len(b)-skip]
	if int64(len(a))*int64(len(b)) > 12_000_000 {
		return unavailable
	}
	m := difflib.NewMatcher(a, b)
	var h strings.Builder
	for _, group := range m.GetGroupedOpCodes(3) {
		first, last := group[0], group[len(group)-1]
		oldStart, newStart := offset+first.I1+1, offset+first.J1+1
		if first.I1 == last.I2 {
			oldStart--
		}
		if first.J1 == last.J2 {
			newStart--
		}
		fmt.Fprintf(&h, "@@ -%d,%d +%d,%d @@\n", oldStart, last.I2-first.I1, newStart, last.J2-first.J1)
		write := func(sign byte, lines []string) {
			for _, line := range lines {
				h.WriteByte(sign)
				h.WriteString(line)
				if !strings.HasSuffix(line, "\n") {
					h.WriteString("\n\\ No newline at end of file\n")
				}
			}
		}
		for _, op := range group {
			switch op.Tag {
			case 'e':
				write(' ', a[op.I1:op.I2])
			case 'r', 'd', 'i':
				write('-', a[op.I1:op.I2])
				write('+', b[op.J1:op.J2])
			}
		}
	}
	return Unified(path, h.String())
}

// Bounded caps the code retained in one stream item while preserving the
// identity of files whose comparison exceeds the remaining budget.
func Bounded(files []File) []File {
	remaining := 512 << 10
	for i := range files {
		f := &files[i]
		if len(f.Hunks) > remaining {
			f.Hunks = ""
			f.Added = 0
			f.Deleted = 0
			f.Unavailable = true
		}
		remaining -= len(f.Hunks)
	}
	return files
}

// GitFiles decodes a cumulative turn patch, including quoted Git paths.
func GitFiles(raw string) []File {
	var files []File
	first, ok := strings.CutPrefix(raw, "diff --git ")
	if !ok {
		return nil
	}
	for part := range strings.SplitSeq(first, "\ndiff --git ") {
		if part == "" || part == "\n" {
			continue
		}
		header, body, _ := strings.Cut(part, "\n")
		path := header
		if _, dest, ok := strings.Cut(header, " b/"); ok {
			path = dest
		}
		var from string
		for line := range strings.SplitSeq(body, "\n") {
			if strings.HasPrefix(line, "@@ ") {
				break
			}
			switch {
			case strings.HasPrefix(line, "--- "):
				from = gitPath(line[4:])
			case strings.HasPrefix(line, "+++ "):
				path = gitPath(line[4:])
			case strings.HasPrefix(line, "rename from "):
				from = unquote(line[12:])
			case strings.HasPrefix(line, "rename to "):
				path = unquote(line[10:])
			}
		}
		if path == "/dev/null" {
			path = from
		}
		if !ValidPath(path) {
			continue
		}
		f := Unified(path, body)
		if from != "" && from != "/dev/null" && from != path && ValidPath(from) {
			f.From = from
		}
		if f.Hunks == "" && (f.From != "" || strings.Contains(body, "new file mode ") || strings.Contains(body, "deleted file mode ")) && !strings.Contains(body, "Binary files ") && !strings.Contains(body, "GIT binary patch") && !strings.Contains(body, "@@ ") {
			f.Unavailable = false
		}
		f.Path = strings.Clone(f.Path)
		f.From = strings.Clone(f.From)
		files = append(files, f)
	}
	return Bounded(files)
}

func unquote(s string) string {
	if unquoted, err := strconv.Unquote(s); err == nil {
		return unquoted
	}
	return s
}
func gitPath(s string) string {
	s, _, _ = strings.Cut(s, "\t")
	s = unquote(s)
	if strings.HasPrefix(s, "a/") || strings.HasPrefix(s, "b/") {
		return s[2:]
	}
	return s
}
