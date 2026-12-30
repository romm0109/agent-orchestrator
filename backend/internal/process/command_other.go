//go:build !windows

package process

import "os/exec"

func configureHidden(_ *exec.Cmd) {}

// AllowLongGitPaths does nothing: only Windows limits path length this way.
func AllowLongGitPaths() {}
