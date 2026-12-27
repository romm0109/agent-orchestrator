package pluginhost

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/sessionenv"
)

//go:embed host/host.mjs host/ui.mjs host/check.mjs
var hostFiles embed.FS

const (
	startTimeout = 30 * time.Second
	stopGrace    = 3 * time.Second
	maxLineBytes = 16 << 20
)

// ErrExited reports a call to a plugin whose process has ended.
var ErrExited = errors.New("the plugin stopped")

// CallError is a failure that one side reported to the other.
type CallError struct {
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
}

func (e *CallError) Error() string { return e.Message }

// Handler answers what a plugin asks for. method is "action", "storage.*" or "ui.*".
type Handler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// ActionCall is the params of the "action" method.
type ActionCall struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// StorageCall is the params of the "storage.*" methods.
type StorageCall struct {
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

// WriteHost puts the scripts that run and check plugins into dir.
func WriteHost(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return errors.Errorf("write plugin host: %w", err)
	}
	for _, name := range []string{"host.mjs", "ui.mjs", "check.mjs"} {
		data, err := hostFiles.ReadFile("host/" + name)
		if err != nil {
			return errors.Errorf("write plugin host: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			return errors.Errorf("write plugin host: %w", err)
		}
	}
	return nil
}

func hostScript(dir string) string  { return filepath.Join(dir, "host.mjs") }
func checkScript(dir string) string { return filepath.Join(dir, "check.mjs") }

// Environment is this process's environment without the values that belong to
// Orchestrator or to one agent session.
func Environment() []string {
	var out []string
	for _, entry := range sessionenv.ScrubForDaemon(os.Environ()) {
		key, _, _ := strings.Cut(entry, "=")
		key = sessionenv.NormalizeKey(key)
		if strings.HasPrefix(key, "AO_") || strings.HasPrefix(key, "NODE_") {
			continue
		}
		out = append(out, entry)
	}
	return out
}

// Config says how to start a plugin.
type Config struct {
	Node    string
	HostDir string
	// Dir is where the plugin's files are.
	Dir      string
	Manifest Manifest
	// Uses is what the user approved.
	Uses   domain.PluginUses
	Handle Handler
	// Log gets everything the plugin prints.
	Log io.Writer
}

type message struct {
	ID     int64           `json:"id"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *CallError      `json:"error,omitempty"`
}

// Process is one running plugin.
type Process struct {
	cfg    Config
	ctx    context.Context
	cancel context.CancelFunc
	stdin  io.WriteCloser
	done   chan struct{}
	err    error

	writeMu sync.Mutex
	mu      sync.Mutex
	lastID  int64
	pending map[int64]chan message
}

type startParams struct {
	Main   string            `json:"main"`
	Plugin Manifest          `json:"plugin"`
	Uses   domain.PluginUses `json:"uses"`
	Places []PlaceSpec       `json:"places"`
}

// Start runs a plugin and returns once its setup function has finished. The
// process lives until Stop, or until ctx ends.
func Start(ctx context.Context, cfg Config) (*Process, error) {
	ctx, cancel := context.WithCancel(ctx)
	cmd := aoprocess.CommandContext(ctx, cfg.Node, "--disable-warning=ExperimentalWarning", hostScript(cfg.HostDir)) //nolint:gosec // Orchestrator's own packaged Node and script.
	aoprocess.ConfigureTreeCancellation(cmd)
	cmd.WaitDelay = stopGrace
	cmd.Dir = cfg.Dir
	cmd.Env = Environment()
	cmd.Stderr = cfg.Log
	p := &Process{cfg: cfg, ctx: ctx, cancel: cancel, done: make(chan struct{}), pending: map[int64]chan message{}}
	cmd.Stdout = &lineWriter{line: p.receive}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, errors.Errorf("start plugin: %w", err)
	}
	p.stdin = stdin
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, errors.Errorf("start plugin: %w", err)
	}
	go p.wait(cmd)
	startCtx, stopStart := context.WithTimeout(ctx, startTimeout)
	defer stopStart()
	params := startParams{Main: filepath.Join(cfg.Dir, filepath.FromSlash(cfg.Manifest.Main)), Plugin: cfg.Manifest, Uses: cfg.Uses, Places: Places}
	if err := p.Call(startCtx, "start", params, nil); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = errors.Errorf("the plugin did not finish starting in %s", startTimeout)
		}
		p.Stop()
		return nil, err
	}
	return p, nil
}

func (p *Process) wait(cmd *exec.Cmd) {
	err := cmd.Wait()
	p.cancel()
	if err == nil {
		err = errors.New("exit status 0")
	}
	p.err = err
	close(p.done)
}

// Done is closed when the process has ended.
func (p *Process) Done() <-chan struct{} { return p.done }

// Err says how the process ended. Read it after Done.
func (p *Process) Err() error { return p.err }

// Stop ends the process and waits for it.
func (p *Process) Stop() {
	_ = p.stdin.Close()
	select {
	case <-p.done:
	case <-time.After(stopGrace):
	}
	p.cancel()
	<-p.done
}

// Call asks the plugin's process for something and waits for the answer. The
// host answers "start", "event", "ping" and "ui.*".
func (p *Process) Call(ctx context.Context, method string, params, out any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return errors.Errorf("call plugin: %w", err)
	}
	reply := make(chan message, 1)
	p.mu.Lock()
	p.lastID++
	id := p.lastID
	p.pending[id] = reply
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
	}()
	go func() { _ = p.write(message{ID: id, Method: method, Params: data}) }()
	select {
	case answer := <-reply:
		if answer.Error != nil {
			return answer.Error
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(answer.Result, out)
	case <-p.done:
		return errors.Errorf("%w: %w", ErrExited, p.err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Process) write(m message) error {
	data, err := json.Marshal(m)
	if err != nil {
		return errors.Errorf("write to plugin: %w", err)
	}
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	_, err = p.stdin.Write(append(data, '\n'))
	return err
}

func (p *Process) receive(line []byte) {
	var m message
	if err := json.Unmarshal(line, &m); err != nil {
		_, _ = p.cfg.Log.Write(append(line, '\n'))
		return
	}
	if m.Method != "" {
		go p.answer(m)
		return
	}
	p.mu.Lock()
	reply := p.pending[m.ID]
	delete(p.pending, m.ID)
	p.mu.Unlock()
	if reply != nil {
		reply <- m
	}
}

func (p *Process) answer(m message) {
	reply := message{ID: m.ID}
	result, err := p.cfg.Handle(p.ctx, m.Method, m.Params)
	if err == nil {
		reply.Result, err = json.Marshal(result)
	}
	if err != nil {
		reply.Result = nil
		var known *CallError
		if !errors.As(err, &known) {
			known = &CallError{Message: err.Error()}
		}
		reply.Error = known
	}
	_ = p.write(reply)
}

type lineWriter struct {
	line func([]byte)
	rest []byte
}

func (w *lineWriter) Write(data []byte) (int, error) {
	n := len(data)
	for {
		before, after, found := bytes.Cut(data, []byte{'\n'})
		w.rest = append(w.rest, before...)
		if len(w.rest) > maxLineBytes {
			return 0, errors.New("the plugin sent a message that is too large")
		}
		if !found {
			return n, nil
		}
		if len(w.rest) > 0 {
			w.line(w.rest)
		}
		w.rest, data = nil, after
	}
}
