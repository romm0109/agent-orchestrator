//go:build !windows

package process

import (
	"syscall"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// End asks one process to stop, or ends it when force is set. A process that
// is already gone is not an error.
func End(pid int, force bool) error {
	sig := syscall.SIGTERM
	if force {
		sig = syscall.SIGKILL
	}
	if err := syscall.Kill(pid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}
