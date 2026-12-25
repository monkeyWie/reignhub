package provider

import "context"

// SessionDirectoryReader reports the actual execution directory without
// resuming a session, opening its history or acquiring its writer.
type SessionDirectoryReader interface {
	SessionDirectory(context.Context, string) (string, error)
}
