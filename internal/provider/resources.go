package provider

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode"
)

// ComposerResource is the selectable identity. Keep descriptions, tool schemas,
// endpoint configuration and authorization details inside the adapter.
type ComposerResource struct {
	Kind   string `json:"kind"`
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
	Server string `json:"server,omitempty"`
}

type ResourceLister interface {
	ComposerResources(ctx context.Context, cwd string) ([]ComposerResource, error)
}

type resourceSessionKey struct{}
type composerResourcesKey struct{}

// WithResourceSession scopes a read to an existing session when available.
// Inspecting the catalogue must never create or resume a conversation.
func WithResourceSession(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, resourceSessionKey{}, id)
}

func ResourceSession(ctx context.Context) string {
	id, _ := ctx.Value(resourceSessionKey{}).(string)
	return id
}

// WithComposerResources carries host-validated choices on a single submission.
func WithComposerResources(ctx context.Context, items []ComposerResource) context.Context {
	return context.WithValue(ctx, composerResourcesKey{}, slices.Clone(items))
}

func SelectedResources(ctx context.Context) []ComposerResource {
	items, _ := ctx.Value(composerResourcesKey{}).([]ComposerResource)
	return items
}

// ReadResourceLists keeps skills usable when MCP discovery is unavailable
// and vice versa. Both reads share a deadline and finish before we return.
func ReadResourceLists(ctx context.Context, skills, mcp func(context.Context) ([]ComposerResource, error)) ([]ComposerResource, error) {
	read, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var first []ComposerResource
	var skillErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		first, skillErr = skills(read)
	}()
	second, mcpErr := mcp(read)
	<-done
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(first)+len(second) == 0 {
		if skillErr != nil || mcpErr != nil {
			// Native error messages can include configuration and credentials.
			return nil, ErrUnavailable
		}
		return []ComposerResource{}, nil
	}
	return append(first, second...), nil
}

// ResourceList bounds each native catalogue and preserves provider order.
type ResourceList struct {
	Items []ComposerResource
	seen  map[ComposerResource]bool
	bytes int
}

func (l *ResourceList) Add(item ComposerResource) error {
	if l.seen[item] || !validResourceName(item.Name) ||
		item.Kind == "tool" && !validResourceName(item.Server) ||
		len(item.Path) > 4096 || strings.IndexFunc(item.Path, unicode.IsControl) >= 0 {
		return nil
	}
	l.bytes += len(item.Name) + len(item.Path) + len(item.Server)
	if l.bytes > 384<<10 || len(l.Items) >= 2048 {
		return errors.New("too many composer resources")
	}
	if l.seen == nil {
		l.seen = make(map[ComposerResource]bool)
	}
	l.seen[item] = true
	l.Items = append(l.Items, item)
	return nil
}

func validResourceName(s string) bool {
	return s != "" && len(s) <= 256 && s == strings.TrimSpace(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}
