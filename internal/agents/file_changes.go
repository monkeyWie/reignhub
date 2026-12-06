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
