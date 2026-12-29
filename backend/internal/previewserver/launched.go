package previewserver

import (
	"os/exec"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Launched is a process group that only its starter may stop.
type Launched struct {
	cmd     *exec.Cmd
	started string
}

// Launch starts cmd at the head of its own process group.
func Launch(cmd *exec.Cmd) (*Launched, error) {
	ownGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, errors.Errorf("start %s: %w", cmd.Path, err)
	}
	return &Launched{cmd: cmd, started: previewProcessStartTime(cmd.Process.Pid)}, nil
}

// PID is the group's first process.
func (l *Launched) PID() int { return l.cmd.Process.Pid }

// Wait waits for the first process to end.
func (l *Launched) Wait() error { return l.cmd.Wait() }

// Terminate asks the group to stop.
func (l *Launched) Terminate() error { return terminatePreviewProcess(l.cmd, l.started) }

// Kill ends the group.
func (l *Launched) Kill() error { return forceKillPreviewProcess(l.cmd, l.started) }
