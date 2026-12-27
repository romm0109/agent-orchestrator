package docker

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/dockerreap"
	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
	"github.com/aoagents/agent-orchestrator/backend/internal/runfile"
)

// containerPort is where ao finds the daemon inside a container. It is far from
// the ports that projects use, unlike the daemon's own.
const containerPort = 43117

const (
	bridgeReadyTimeout = 30 * time.Second
	bridgeRetryMax     = 10 * time.Second
	readyPath          = "/ready"
	tunnelPath         = "/tunnel"
)

func (e *Engine) sessionRoot(session string) string {
	return filepath.Join(e.opts.DataDir, "worktrees", box.DockerDir, "project", session)
}

func runDir(root string) string  { return filepath.Join(box.DockerState(root), "run") }
func runFile(root string) string { return filepath.Join(runDir(root), "running.json") }

// bridge carries one container's requests to the daemon over the standard
// input and output of a command in it, so no network port opens.
type bridge struct {
	mu    sync.Mutex
	ready chan struct{}
	open  bool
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
		go e.serveBridge(container, b)
	}
	e.bridgeMu.Unlock()
	return b.wait(ctx)
}

func (e *Engine) serveBridge(container string, b *bridge) {
	retry := 100 * time.Millisecond
	for {
		started := time.Now()
		err := e.runBridge(container, b)
		b.setReady(false)
		if e.ctx.Err() != nil || !e.running(container) {
			e.bridgeMu.Lock()
			delete(e.bridges, container)
			e.bridgeMu.Unlock()
			return
		}
		e.opts.Log.Warn("container lost its connection to Orchestrator; reconnecting", "container", container, "error", err)
		if time.Since(started) > bridgeRetryMax {
			retry = 100 * time.Millisecond
		}
		select {
		case <-e.ctx.Done():
		case <-time.After(retry):
		}
		retry = min(2*retry, bridgeRetryMax)
	}
}

// running keeps the bridge of a container it cannot check: a failed probe is
// not proof that the container stopped.
func (e *Engine) running(container string) bool {
	ctx, cancel := context.WithTimeout(e.ctx, probeTimeout)
	defer cancel()
	state, err := e.docker(ctx, "ps", "-a", "--filter", "name=^/"+container+"$", "--format", "{{.State}}")
	return err != nil || state == "running"
}

func (e *Engine) runBridge(container string, b *bridge) error {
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
	mux := http.NewServeMux()
	mux.HandleFunc(readyPath, func(http.ResponseWriter, *http.Request) { b.setReady(true) })
	mux.HandleFunc(tunnelPath, func(w http.ResponseWriter, r *http.Request) { tunnel(w, r, e.opts.Port) })
	(&http2.Server{}).ServeConn(&pipeConn{Reader: stdout, Writer: stdin, close: stdin.Close}, &http2.ServeConnOpts{
		Context: e.ctx, Handler: mux,
	})
	_ = stdin.Close()
	if err := cmd.Wait(); err != nil {
		return errors.Errorf("%w: %s", err, tail(stderr.String(), 500))
	}
	return nil
}

func tunnel(w http.ResponseWriter, r *http.Request, port int) {
	conn, err := (&net.Dialer{}).DialContext(r.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = conn.Close() }()
	stop := context.AfterFunc(r.Context(), func() { _ = conn.Close() })
	defer stop()
	flush := http.NewResponseController(w).Flush
	if flush() != nil {
		return
	}
	go func() {
		_, _ = io.Copy(conn, r.Body)
		_ = conn.(*net.TCPConn).CloseWrite()
	}()
	_, _ = io.Copy(flushWriter{w, flush}, conn)
}

type flushWriter struct {
	io.Writer
	flush func() error
}

func (w flushWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	if err != nil {
		return n, err
	}
	return n, w.flush()
}

// pipeConn is a net.Conn over a command's pipes.
type pipeConn struct {
	io.Reader
	io.Writer
	close func() error
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

func (c *pipeConn) Close() error                   { return c.close() }
func (*pipeConn) LocalAddr() net.Addr              { return pipeAddr{} }
func (*pipeConn) RemoteAddr() net.Addr             { return pipeAddr{} }
func (*pipeConn) SetDeadline(time.Time) error      { return nil }
func (*pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (*pipeConn) SetWriteDeadline(time.Time) error { return nil }

// Bridge runs in the container. It listens on the container's own loopback and
// passes each connection to the daemon until in ends.
func Bridge(ctx context.Context, in io.Reader, out io.Writer, port int) error {
	var listener net.Listener
	var err error
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			return errors.Errorf("listen for ao in the container: %w", err)
		}
	}
	defer func() { _ = listener.Close() }()
	closed := make(chan struct{})
	client, err := (&http2.Transport{AllowHTTP: true}).NewClientConn(&pipeConn{
		Reader: &closingReader{Reader: in, closed: closed}, Writer: out, close: func() error { return nil },
	})
	if err != nil {
		return errors.Errorf("connect to Orchestrator: %w", err)
	}
	ready, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://daemon"+readyPath, http.NoBody)
	if err != nil {
		return err
	}
	response, err := client.RoundTrip(ready)
	if err != nil {
		return errors.Errorf("connect to Orchestrator: %w", err)
	}
	_ = response.Body.Close()
	go func() {
		<-closed
		_ = listener.Close()
	}()
	for {
		conn, err := listener.Accept()
		if err != nil {
			return nil //nolint:nilerr // The daemon closed the bridge.
		}
		go forward(ctx, client, conn)
	}
}

func forward(ctx context.Context, client *http2.ClientConn, conn net.Conn) {
	defer func() { _ = conn.Close() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://daemon"+tunnelPath, io.NopCloser(conn))
	if err != nil {
		return
	}
	response, err := client.RoundTrip(request)
	if err != nil {
		return
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusOK {
		_, _ = io.Copy(conn, response.Body)
	}
}

type closingReader struct {
	io.Reader
	once   sync.Once
	closed chan struct{}
}

func (r *closingReader) Read(p []byte) (int, error) {
	n, err := r.Reader.Read(p)
	if err != nil {
		r.once.Do(func() { close(r.closed) })
	}
	return n, err
}

// Resume reconnects the containers that kept running while the daemon was away.
func (e *Engine) Resume(ctx context.Context) {
	if _, err := os.Stat(e.root()); err != nil {
		return
	}
	out, err := e.docker(ctx, "ps", "--filter", "label="+dataLabel+"="+e.dataKey(),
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
