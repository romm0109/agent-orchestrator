//go:build windows

package process

import (
	"context"
	"os/exec"
	"syscall"
)

// ShellCommandContext runs command the way the user's shell would read it.
func ShellCommandContext(ctx context.Context, command string) *exec.Cmd {
	cmd := CommandContext(ctx, "cmd")
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// cmd.exe needs shell text, not Go's Windows argv escaping. /s removes
	// the enclosing quotes even when the command starts with a quoted path.
	cmd.SysProcAttr.CmdLine = syscall.EscapeArg(cmd.Path) + ` /d /s /c "` + command + `"`
	return cmd
}
