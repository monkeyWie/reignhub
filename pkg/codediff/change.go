// Package codediff normalizes file changes explicitly reported by an Agent.
package codediff

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxPatchBytes bounds one normalized unified diff stored on the host or
	// loaded on demand by a controller, matching the text preview size limit.
	MaxPatchBytes = 8 << 20
	// MaxCompareBytes bounds combined old+new input bytes accepted by Compare.
	MaxCompareBytes = 16 << 20
	// InlinePatchBytes and InlineTurnBytes cap hunks embedded directly in
	// transcript JSON when a host asset store is available. Larger patches are
	// offloaded to the session store and fetched on demand.
	InlinePatchBytes = 4 << 10
	InlineTurnBytes  = 16 << 10
	// FallbackInlineBudget bounds inline hunks when no asset store is attached.
	FallbackInlineBudget = 512 << 10
)

// File carries change metadata for one path. Small diffs may inline Hunks;
// larger diffs carry session-scoped asset metadata fetched on demand so
// transcripts stay compact while preserving exact line counts and complete diffs.
type File struct {
	Path        string `json:"path"`
	From        string `json:"from,omitempty"`
	Hunks       string `json:"hunks,omitempty"`
	Added       int    `json:"added,omitempty"`
	Deleted     int    `json:"deleted,omitempty"`
	AssetID     string `json:"assetId,omitempty"`
	AssetSize   int64  `json:"assetSize,omitempty"`
	AssetSHA256 string `json:"assetSha256,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

// Empty reports whether the entry represents a no-op change with no rename,
// patch body, stored reference or unavailable marker.
func (f File) Empty() bool {
	return f.Added == 0 && f.Deleted == 0 && f.Hunks == "" && f.AssetID == "" && f.From == "" && !f.Unavailable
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

// trimCommonBytes strips identical leading and trailing lines in O(N) without
// allocating line slices for unchanged regions, keeping three context lines on
// either side of the first and last differing byte.
func trimCommonBytes(old, newText string) (oldMid, newMid string, offset int) {
	limit := min(len(old), len(newText))
	first := 0
	for first < limit && old[first] == newText[first] {
		first++
	}
	// Find the start of the line containing first, then back up 3 context lines.
	ctxStart := first
	for ctxStart > 0 && old[ctxStart-1] != '\n' {
		ctxStart--
	}
	for range 3 {
		if ctxStart == 0 {
			break
		}
		ctxStart-- // step before the '\n'
		for ctxStart > 0 && old[ctxStart-1] != '\n' {
			ctxStart--
		}
	}
	offset = strings.Count(old[:ctxStart], "\n")
	oldMid, newMid = old[ctxStart:], newText[ctxStart:]

	// Find identical trailing bytes strictly after the first difference.
	minDiffPos := first - ctxStart
	maxTail := min(len(oldMid), len(newMid)) - minDiffPos
	tail := 0
	for tail < maxTail && oldMid[len(oldMid)-1-tail] == newMid[len(newMid)-1-tail] {
		tail++
	}
	if tail == 0 {
		return oldMid, newMid, offset
	}
	// Advance past the line containing the last change plus 3 context lines.
	oldPos := len(oldMid) - tail
	// Move to the end of the current line (after its '\n').
	if idx := strings.IndexByte(oldMid[oldPos:], '\n'); idx < 0 {
		return oldMid, newMid, offset
	} else {
		oldPos += idx + 1
	}
	for range 3 {
		if oldPos >= len(oldMid) {
			break
		}
		idx := strings.IndexByte(oldMid[oldPos:], '\n')
		if idx < 0 {
			oldPos = len(oldMid)
			break
		}
		oldPos += idx + 1
	}
	if oldPos < len(oldMid) {
		drop := len(oldMid) - oldPos
		oldMid = oldMid[:oldPos]
		newMid = newMid[:len(newMid)-drop]
	}
	return oldMid, newMid, offset
}

// Compare computes a unified diff from full before/after text using common
// prefix/suffix trimming and linear-space Myers line diff.
func Compare(path, old, newText string) File {
	unavailable := File{Path: path, Unavailable: true}
	if !ValidPath(path) || len(old)+len(newText) > MaxCompareBytes || strings.ContainsRune(old, 0) || strings.ContainsRune(newText, 0) || !utf8.ValidString(old) || !utf8.ValidString(newText) {
		return unavailable
	}
	if strings.Contains(old, "\r\n") {
		old = strings.ReplaceAll(old, "\r\n", "\n")
	}
	if strings.Contains(newText, "\r\n") {
		newText = strings.ReplaceAll(newText, "\r\n", "\n")
	}
	if old == newText {
		return File{Path: path}
	}
	oldMid, newMid, offset := trimCommonBytes(old, newText)
	a, b := contentLines(oldMid), contentLines(newMid)
	groups := groupDiffOps(computeMyers(a, b), 3)
	if len(groups) == 0 {
		return File{Path: path}
	}
	var h strings.Builder
	var added, deleted int
	write := func(sign byte, lines []string) bool {
		for _, line := range lines {
			extra := 1 + len(line)
			if !strings.HasSuffix(line, "\n") {
				extra += len("\n\\ No newline at end of file\n")
			}
			if h.Len()+extra > MaxPatchBytes {
				return false
			}
			h.WriteByte(sign)
			h.WriteString(line)
			if !strings.HasSuffix(line, "\n") {
				h.WriteString("\n\\ No newline at end of file\n")
			}
		}
		return true
	}
	for _, group := range groups {
		first, last := group[0], group[len(group)-1]
		oldStart, newStart := offset+first.i1+1, offset+first.j1+1
		oldCount, newCount := last.i2-first.i1, last.j2-first.j1
		if oldCount == 0 {
			oldStart--
		}
		if newCount == 0 {
			newStart--
		}
		fmt.Fprintf(&h, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, newStart, newCount)
		if h.Len() > MaxPatchBytes {
			return unavailable
		}
		for _, op := range group {
			switch op.tag {
			case 'e':
				if !write(' ', a[op.i1:op.i2]) {
					return unavailable
				}
			case 'd':
				deleted += op.i2 - op.i1
				if !write('-', a[op.i1:op.i2]) {
					return unavailable
				}
			case 'i':
				added += op.j2 - op.j1
				if !write('+', b[op.j1:op.j2]) {
					return unavailable
				}
			}
		}
	}
	return File{Path: path, Hunks: h.String(), Added: added, Deleted: deleted}
}

// Bounded caps inline hunks retained in one stream item when no host asset
// store is available. Stored references (AssetID != "") are always preserved.
func Bounded(files []File) []File {
	remaining := FallbackInlineBudget
	for i := range files {
		f := &files[i]
		if f.AssetID != "" {
			continue
		}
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

// Offload keeps tiny patches inline for zero-latency rendering and archives
// larger patches via store so transcripts remain lightweight while keeping
// exact line counts and complete diffs for every file.
func Offload(files []File, store func(hunks string) (id, sha string, size int64, err error)) []File {
	if store == nil {
		return Bounded(files)
	}
	inlineRemaining := InlineTurnBytes
	for i := range files {
		f := &files[i]
		if f.Unavailable || f.Hunks == "" || f.AssetID != "" {
			continue
		}
		if len(f.Hunks) <= InlinePatchBytes && len(f.Hunks) <= inlineRemaining {
			inlineRemaining -= len(f.Hunks)
			continue
		}
		id, sha, size, err := store(f.Hunks)
		if err == nil && id != "" {
			f.AssetID = id
			f.AssetSHA256 = sha
			f.AssetSize = size
			f.Hunks = ""
			continue
		}
		if len(f.Hunks) <= inlineRemaining {
			inlineRemaining -= len(f.Hunks)
			continue
		}
		f.Hunks = ""
		f.Added = 0
		f.Deleted = 0
		f.Unavailable = true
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
	return files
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
