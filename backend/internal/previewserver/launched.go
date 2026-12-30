package previewserver

import (
	"os/exec"
	"sync"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Launched is a process group that only its starter may stop.
type Launched struct {
	cmd     *exec.Cmd
	started string
	release func()
}

// Launch starts cmd at the head of its own process group.
func Launch(cmd *exec.Cmd) (*Launched, error) {
	ownGroup(cmd)
	release, err := startOwned(cmd)
	if err != nil {
		return nil, errors.Errorf("start %s: %w", cmd.Path, err)
	}
	return &Launched{cmd: cmd, started: previewProcessStartTime(cmd.Process.Pid), release: sync.OnceFunc(release)}, nil
}

// PID is the group's first process.
func (l *Launched) PID() int { return l.cmd.Process.Pid }

// Wait waits for the first process to end.
func (l *Launched) Wait() error {
	defer l.release()
	return l.cmd.Wait()
}

// Terminate asks the group to stop.
func (l *Launched) Terminate() error { return l.end(false) }

// Kill ends the group.
func (l *Launched) Kill() error { return l.end(true) }
