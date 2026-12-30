//go:build windows

package process

import (
	"os"
	"os/exec"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func configureHidden(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
		HideWindow:    true,
	}
}

// AllowLongGitPaths lets every git this process and its children run use paths
// over 260 characters, whatever the user's git config says. It sets the variable
// behind `git -c` because GIT_CONFIG_COUNT needs git 2.31.
func AllowLongGitPaths() {
	const key = "GIT_CONFIG_PARAMETERS"
	_ = os.Setenv(key, strings.TrimSpace(os.Getenv(key)+" 'core.longpaths=true'"))
}
