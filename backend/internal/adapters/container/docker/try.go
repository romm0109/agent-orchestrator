package docker

import (
	"context"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const memorySampleInterval = time.Second

// BeginTry makes the session a throwaway one that runs setup without any login.
func (e *Engine) BeginTry(session domain.SessionID, harness domain.AgentHarness, setup domain.DockerSetup) error {
	e.tries.Store(string(session), &setup)
	e.appsMu.Lock()
	e.starts[string(session)] = &appStart{done: make(chan struct{}), cancel: func() {}}
	e.appsMu.Unlock()
	return box.MarkDocker(e.opts.DataDir, string(session), string(harness))
}

// TryStep names what the try-out is doing.
func (e *Engine) TryStep(session domain.SessionID) string {
	e.appsMu.Lock()
	defer e.appsMu.Unlock()
	if start := e.starts[string(session)]; start != nil {
		return start.step
	}
	return ""
}

// RunTry starts everything in the try-out's clone and runs the tests. It
// returns the most memory the containers used.
func (e *Engine) RunTry(ctx context.Context, root string) (int64, error) {
	var peak atomic.Int64
	sampling, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for sampling.Err() == nil {
			if used := e.memoryUse(sampling, sessionOf(root)); used > peak.Load() {
				peak.Store(used)
			}
			select {
			case <-sampling.Done():
			case <-time.After(memorySampleInterval):
			}
		}
	}()
	err := e.tryAll(ctx, root)
	stop()
	<-done
	return peak.Load(), err
}

func (e *Engine) tryAll(ctx context.Context, root string) error {
	name, _, err := e.ensure(ctx, root)
	if err != nil {
		return err
	}
	session := sessionOf(root)
	setup, err := e.pinnedSetup(session)
	if err != nil || setup == nil {
		return errors.Join(errors.New("the try-out has no setup"), err)
	}
	if err := e.checkFolders(ctx, name, root, setup); err != nil {
		return err
	}
	if err := e.startApps(ctx, root, startOptions{servicesOnly: len(setup.Apps) == 0}); err != nil {
		return err
	}
	return e.runCommands(ctx, name, session, "running the tests", setup.Test)
}

// A folder kept in the container would hide the project's own files in it.
func (e *Engine) checkFolders(ctx context.Context, name, root string, setup *domain.DockerSetup) error {
	for _, folder := range setup.Folders {
		dir, base := filepath.Split(filepath.Join(root, folder))
		tracked, err := e.docker(ctx, "exec", "-w", filepath.Clean(dir), name, "git", "-c", "safe.directory=*", "ls-files", "--", base)
		if err != nil {
			return err
		}
		if tracked != "" {
			return errors.Errorf("folders: %q holds files of the project (%s), which would be hidden", folder, strings.SplitN(tracked, "\n", 2)[0])
		}
	}
	return nil
}

// EndTry removes everything the try-out made except its clone.
func (e *Engine) EndTry(ctx context.Context, session domain.SessionID) error {
	err := e.Remove(ctx, session)
	e.tries.Delete(string(session))
	e.appsMu.Lock()
	delete(e.starts, string(session))
	e.appsMu.Unlock()
	return err
}

// Memory returns the memory Docker has for all containers.
func (e *Engine) Memory(ctx context.Context) int64 {
	out, err := e.docker(ctx, "info", "--format", "{{.MemTotal}}")
	if err != nil {
		return 0
	}
	total, _ := strconv.ParseInt(out, 10, 64)
	return total
}

func (e *Engine) memoryUse(ctx context.Context, session string) int64 {
	return e.containersMemory(ctx, e.containerName(session))
}

func (e *Engine) containersMemory(ctx context.Context, prefix string) int64 {
	names, err := e.docker(ctx, "ps", "-q", "--filter", "name=^/"+prefix)
	if err != nil || names == "" {
		return 0
	}
	out, err := e.docker(ctx, append([]string{"stats", "--no-stream", "--format", "{{.MemUsage}}"}, strings.Fields(names)...)...)
	if err != nil {
		return 0
	}
	var total int64
	for _, line := range strings.Split(out, "\n") {
		used, _, _ := strings.Cut(line, "/")
		total += parseSize(strings.TrimSpace(used))
	}
	return total
}

func parseSize(text string) int64 {
	for _, unit := range []struct {
		suffix string
		bytes  float64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}, {"B", 1}} {
		if number, ok := strings.CutSuffix(text, unit.suffix); ok {
			value, _ := strconv.ParseFloat(number, 64)
			return int64(value * unit.bytes)
		}
	}
	return 0
}
