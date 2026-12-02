package host

import (
	"context"
	"os/exec"
	"strings"
)

func showAuthorizationWindow(ctx context.Context, app string) {
	if strings.HasSuffix(app, ".app") {
		cmd := exec.CommandContext(ctx, "/usr/bin/open", app)
		// Let Launch Services supply the user's GUI session environment.
		cmd.Env = []string{}
		_ = cmd.Run()
	}
}
