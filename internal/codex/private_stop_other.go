//go:build (!darwin && !linux && !windows) || ios || android

package codex

import "context"

const canStopPrivateListener = false

func stopPrivateListener(context.Context, string, string, func()) error { return errPrivateOwner }
