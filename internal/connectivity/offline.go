package connectivity

import "context"

type independentKey struct{}

// IndependentOnly limits this attempt to paired routes while the directory
// reports the host offline. Explicit retries always get a new context.
func IndependentOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, independentKey{}, true)
}

func SkipService(ctx context.Context) bool { return ctx.Value(independentKey{}) == true }
