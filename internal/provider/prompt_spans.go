package provider

import (
	"context"
	"fmt"
	"path"
	"strconv"
	"strings"

	"github.com/monkeyWie/reignhub/internal/swarm"
)

// PromptSpan records one picker selection, including repeated selections.
// Offsets are UTF-8 byte positions in the submitted text, end exclusive.
type PromptSpan struct {
	Start int    `json:"start"`
	End   int    `json:"end"`
	Label string `json:"label"`
}

type PromptSpans []PromptSpan

// PromptRoute is the public part of an expanded reference. A display span
// never authorizes delegation or supplies a profile's private instructions.
type PromptRoute struct {
	Agent, Device, Profile string
}

func (r PromptRoute) Expand(label string, multiple bool) string {
	if r.Agent == "" {
		return fmt.Sprintf("%s (Device Link, device=%q)", label, r.Device)
	}
	suffix := ""
	switch {
	case r.Profile != "" && multiple:
		suffix = ", agent plan route --profile " + r.Profile + " auto"
	case r.Profile != "":
		suffix = ", agent run --profile " + r.Profile
	case multiple:
		suffix = ", use agent plan for multiple tasks"
	}
	return fmt.Sprintf("%s (Agent Swarm, agent=%q, device=%q%s)", label, r.Agent, r.Device, suffix)
}

// Route checks only an explicitly annotated range. Native clients can edit
// text while retaining stale elements. Require an exact round trip before
// hiding any bytes, including the profile revision and plan suffix.
func (s PromptSpan) Route(text string) (PromptRoute, bool) {
	var r PromptRoute
	if s.Start < 0 || s.End <= s.Start || s.End > len(text) || s.End-s.Start > 32<<10 ||
		len(s.Label) < 2 || len(s.Label) > 8192 || strings.ContainsAny(s.Label, "\r\n\x00") {
		return r, false
	}
	value := text[s.Start:s.End]
	if s.Label[0] == '@' && strings.HasPrefix(value, "@\"") {
		file, err := strconv.Unquote(value[1:])
		return r, err == nil && (s.Label == "@"+path.Base(file) || s.Label == "@"+path.Base(file)+"/")
	}
	body, ok := strings.CutPrefix(value, s.Label)
	if !ok || s.Label[0] != '#' {
		return r, false
	}
	if strings.HasPrefix(body, " (Device Link,") {
		_, _ = fmt.Sscanf(body, " (Device Link, device=%q)", &r.Device)
	} else {
		if n, _ := fmt.Sscanf(body, " (Agent Swarm, agent=%q, device=%q", &r.Agent, &r.Device); n != 2 || r.Agent == "" {
			return r, false
		}
		if i := strings.LastIndex(body, " --profile "); i >= 0 {
			ref := strings.TrimSuffix(strings.TrimSuffix(body[i+len(" --profile "):], ")"), " auto")
			if swarm.ValidRoute(ref) {
				r.Profile = ref
			}
		}
	}
	return r, r.Device != "" && (value == r.Expand(s.Label, false) || value == r.Expand(s.Label, true))
}

func (spans PromptSpans) Valid(text string) bool {
	if len(spans) > 256 {
		return false
	}
	end := 0
	for _, s := range spans {
		if s.Start < end {
			return false
		}
		if _, ok := s.Route(text); !ok {
			return false
		}
		end = s.End
	}
	return true
}

func (spans PromptSpans) PlainText(text string) string {
	if len(spans) == 0 || !spans.Valid(text) {
		return text
	}
	var out strings.Builder
	last := 0
	for _, s := range spans {
		out.WriteString(text[last:s.Start])
		out.WriteString(s.Label)
		last = s.End
	}
	out.WriteString(text[last:])
	return out.String()
}

type promptSpansKey struct{}

func WithPromptSpans(ctx context.Context, spans PromptSpans) context.Context {
	if len(spans) == 0 {
		return ctx
	}
	return context.WithValue(ctx, promptSpansKey{}, spans)
}

func SelectedSpans(ctx context.Context) PromptSpans {
	spans, _ := ctx.Value(promptSpansKey{}).(PromptSpans)
	return spans
}
