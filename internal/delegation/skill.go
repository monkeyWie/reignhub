package delegation

import (
	"context"
	"sync"
)

type skillKey struct{}

// WithSkill lets providers with native Skill input resolve the host's managed
// path once per submission. Other providers never need to read the file.
func WithSkill(ctx context.Context, resolve func() string) context.Context {
	return context.WithValue(ctx, skillKey{}, sync.OnceValue(resolve))
}

func Skill(ctx context.Context) string {
	resolve, _ := ctx.Value(skillKey{}).(func() string)
	if resolve == nil {
		return ""
	}
	return resolve()
}
