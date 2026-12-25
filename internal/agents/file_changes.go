package agents

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/monkeyWie/reignhub/pkg/codediff"
)

func editPath(input json.RawMessage) string {
	var args struct {
		Path         string
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	}
	if json.Unmarshal(input, &args) != nil {
		return ""
	}
	for _, path := range []string{args.FilePath, args.Path, args.NotebookPath} {
		if codediff.ValidPath(path) {
			return path
		}
	}
	return ""
}

func piEditPath(name string, input json.RawMessage) string {
	if name == "edit" || name == "write" {
		return editPath(input)
	}
	return ""
}

func piFileResult(path string, details json.RawMessage) []codediff.File {
	if path == "" {
		return nil
	}
	var data struct{ Patch string }
	_ = json.Unmarshal(details, &data)
	return []codediff.File{codediff.Unified(path, data.Patch)}
}

type zcodeDiff struct {
	Kind, FilePath  string
	Truncated       bool
	StructuredPatch []struct {
		OldStart, OldLines, NewStart, NewLines int
		Lines                                  []string
	}
}

func (d zcodeDiff) changes() []codediff.File {
	if d.Kind != "file_diff" || !codediff.ValidPath(d.FilePath) {
		return nil
	}
	var patch strings.Builder
	for _, h := range d.StructuredPatch {
		if d.Truncated {
			break
		}
		fmt.Fprintf(&patch, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, line := range h.Lines {
			if patch.Len()+len(line) > codediff.MaxPatchBytes {
				return []codediff.File{{Path: d.FilePath, Unavailable: true}}
			}
			patch.WriteString(line)
			patch.WriteByte('\n')
		}
	}
	return []codediff.File{codediff.Unified(d.FilePath, patch.String())}
}

type acpRawDiff struct {
	path, oldText, newText string
}

type acpFileSnapshot struct {
	firstOld string
	latest   string
	computed codediff.File
	dirty    bool
}

// acpTurnDiffTracker accumulates completed ACP file edits for one turn and
// computes net changes from each path's first before-text to its latest
// after-text, avoiding repeated hunks or double-counted lines on multi-edit turns.
type acpTurnDiffTracker struct {
	pending map[string][]acpRawDiff
	files   map[string]*acpFileSnapshot
	order   []string
}

func (t *acpTurnDiffTracker) observe(toolID, status string, diffs []acpRawDiff) bool {
	if toolID == "" {
		return false
	}
	if diffs != nil {
		if t.pending == nil {
			t.pending = map[string][]acpRawDiff{}
		}
		t.pending[toolID] = diffs
	}
	if status == "failed" || status == "cancelled" {
		delete(t.pending, toolID)
		return false
	}
	if status != "completed" {
		return false
	}
	applied := t.pending[toolID]
	delete(t.pending, toolID)
	if len(applied) == 0 {
		return false
	}
	if t.files == nil {
		t.files = map[string]*acpFileSnapshot{}
	}
	changed := false
	for _, d := range applied {
		if !codediff.ValidPath(d.path) {
			continue
		}
		if snap := t.files[d.path]; snap != nil {
			snap.latest = d.newText
			snap.dirty = true
		} else {
			t.files[d.path] = &acpFileSnapshot{firstOld: d.oldText, latest: d.newText, dirty: true}
			t.order = append(t.order, d.path)
		}
		changed = true
	}
	return changed
}

func (t *acpTurnDiffTracker) compute(offload func([]codediff.File) []codediff.File) []codediff.File {
	if len(t.order) == 0 {
		return nil
	}
	var out []codediff.File
	for _, path := range t.order {
		snap := t.files[path]
		if snap == nil {
			continue
		}
		if snap.dirty {
			snap.computed = codediff.Compare(path, snap.firstOld, snap.latest)
			snap.dirty = false
		}
		if !snap.computed.Empty() {
			out = append(out, snap.computed)
		}
	}
	if len(out) == 0 {
		return nil
	}
	if offload != nil {
		return offload(out)
	}
	return codediff.Bounded(out)
}
