//go:build !windows

package process

import (
	"context"
	"os/exec"
)

// ShellCommandContext runs command the way the user's shell would read it.
func ShellCommandContext(ctx context.Context, command string) *exec.Cmd {
	return CommandContext(ctx, "sh", "-c", command)
}
