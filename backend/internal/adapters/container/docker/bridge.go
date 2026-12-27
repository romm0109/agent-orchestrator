package docker

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/containerlink"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/runfile"
)

// Far from the ports that projects use, unlike the daemon's own.
const containerPort = 43117

const (
	bridgeReadyTimeout = 30 * time.Second
	bridgeRetryFirst   = 100 * time.Millisecond
	bridgeRetryMax     = 10 * time.Second
)

func (e *Engine) sessionRoot(session string) string {
	return filepath.Join(e.opts.DataDir, "worktrees", box.DockerDir, "project", session)
}

func runDir(root string) string  { return filepath.Join(box.DockerState(root), "run") }
func runFile(root string) string { return filepath.Join(runDir(root), "running.json") }

// bridge carries requests over a command's pipes, so no network port opens.
type bridge struct {
	mu    sync.Mutex
	ready chan struct{}
	open  bool
	// stopping keeps a container that Orchestrator stops from being reported as lost.
	stopping atomic.Bool
}

func (b *bridge) setReady(open bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if open && !b.open {
		close(b.ready)
	} else if !open && b.open {
		b.ready = make(chan struct{})
	}
	b.open = open
}

func (b *bridge) wait(ctx context.Context) error {
	b.mu.Lock()
	ready := b.ready
	b.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, bridgeReadyTimeout)
	defer cancel()
	select {
	case <-ready:
		return nil
	case <-ctx.Done():
		return errors.Errorf("connect the container to Orchestrator: %w", ctx.Err())
	}
}

func (e *Engine) connect(ctx context.Context, container, session string) error {
	info, err := json.Marshal(runfile.Info{PID: os.Getpid(), Port: containerPort, StartedAt: time.Now()})
	if err != nil {
		return errors.Errorf("describe the daemon: %w", err)
	}
	path := runFile(e.sessionRoot(session))
	saved, readErr := runfile.Read(path)
	if readErr != nil || saved == nil || saved.PID != os.Getpid() {
		if err := writePrivate(path, info); err != nil {
			return err
		}
	}
	e.bridgeMu.Lock()
	b, ok := e.bridges[container]
	if !ok {
		b = &bridge{ready: make(chan struct{})}
		e.bridges[container] = b
		go e.serveBridge(container, session, b)
	}
	e.bridgeMu.Unlock()
	return b.wait(ctx)
}

func (e *Engine) serveBridge(container, session string, b *bridge) {
	retry := bridgeRetryFirst
	for {
		started := time.Now()
		err := e.runBridge(container, session, b)
		b.setReady(false)
		if e.ctx.Err() != nil || b.stopping.Load() || !e.running(container) {
			e.bridgeMu.Lock()
			delete(e.bridges, container)
			e.bridgeMu.Unlock()
			return
		}
		if retry == bridgeRetryFirst {
			e.opts.Log.Warn("container lost its connection to Orchestrator; reconnecting", "container", container, "error", err)
		}
		if time.Since(started) > bridgeRetryMax {
			retry = bridgeRetryFirst
		}
		select {
		case <-e.ctx.Done():
		case <-time.After(retry):
		}
		retry = min(2*retry, bridgeRetryMax)
	}
}

// A failed probe is not proof that the container stopped.
func (e *Engine) running(container string) bool {
	ctx, cancel := context.WithTimeout(e.ctx, probeTimeout)
	defer cancel()
	state, err := e.docker(ctx, "ps", "-a", "--filter", "name=^/"+container+"$", "--format", "{{.State}}")
	return err != nil || state == "running"
}

func (e *Engine) runBridge(container, session string, b *bridge) error {
	binary, err := dockerBinary()
	if err != nil {
		return err
	}
	cmd := aoprocess.CommandContext(e.ctx, binary, "exec", "-i", container,
		"/usr/local/bin/ao", "container-bridge", strconv.Itoa(containerPort))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	containerlink.Serve(e.ctx, stdout, stdin, e.opts.Port, session, func() { b.setReady(true) })
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		return errors.Errorf("%w: %s", err, tail(stderr.String(), 500))
	}
	return nil
}

// Resume reconnects the containers that outlived the last daemon.
func (e *Engine) Resume(ctx context.Context) {
	if _, err := os.Stat(e.root()); err != nil {
		return
	}
	if err := e.removeLabeled(ctx, tryLabel+"="+e.dataKey()); err != nil {
		e.opts.Log.Warn("cannot remove unfinished Docker setup tries", "error", err)
	}
	out, err := e.docker(ctx, "ps", "--filter", "label="+dataLabel+"="+e.dataKey(), "--filter", "label="+loginLabel,
		"--format", `{{.Names}} {{.Label "`+dockerreap.SessionLabel+`"}}`)
	if err != nil {
		e.opts.Log.Warn("cannot list Docker mode containers", "error", err)
		return
	}
	for _, line := range strings.Split(out, "\n") {
		container, session, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || session == "" {
			continue
		}
		go func() {
			if err := e.connect(ctx, container, session); err != nil {
				e.opts.Log.Warn("cannot reconnect a Docker mode container", "container", container, "error", err)
			}
		}()
	}
}
