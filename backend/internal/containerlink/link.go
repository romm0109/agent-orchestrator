// Package containerlink joins a Docker mode container to the daemon over the
// pipes of a docker exec command, so no network port opens.
package containerlink

import (
	"context"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	readyPath  = "/ready"
	tunnelPath = "/tunnel"
	maxTunnels = 1000
)

var fromContainers sync.Map

// FromContainer reports whether a request to the daemon came through a container's link.
func FromContainer(remoteAddr string) bool {
	_, ok := fromContainers.Load(remoteAddr)
	return ok
}

// Session returns the session whose container a request to the daemon came from, or "".
func Session(remoteAddr string) string {
	value, _ := fromContainers.Load(remoteAddr)
	session, _ := value.(string)
	return session
}

func http2Only() *http.Protocols {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return protocols
}

// Serve passes the connections of the session's container to the daemon's port until in ends.
func Serve(ctx context.Context, in io.Reader, out io.WriteCloser, port int, session string, ready func()) {
	mux := http.NewServeMux()
	mux.HandleFunc(readyPath, func(http.ResponseWriter, *http.Request) { ready() })
	mux.HandleFunc(tunnelPath, func(w http.ResponseWriter, r *http.Request) { tunnel(w, r, port, session) })
	listener := &pipeListener{conn: make(chan net.Conn, 1), closed: make(chan struct{})}
	listener.conn <- &pipeConn{Reader: in, Writer: out, close: func() error {
		_ = listener.Close()
		return out.Close()
	}}
	server := &http.Server{
		Handler: mux, Protocols: http2Only(), HTTP2: &http.HTTP2Config{MaxConcurrentStreams: maxTunnels},
		BaseContext: func(net.Listener) context.Context { return ctx }, ReadHeaderTimeout: time.Minute,
	}
	_ = server.Serve(listener)
	_ = server.Close()
}

type pipeListener struct {
	conn   chan net.Conn
	once   sync.Once
	closed chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conn:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (*pipeListener) Addr() net.Addr { return pipeAddr{} }

func tunnel(w http.ResponseWriter, r *http.Request, port int, session string) {
	conn, err := (&net.Dialer{}).DialContext(r.Context(), "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer func() { _ = conn.Close() }()
	address := conn.LocalAddr().String()
	fromContainers.Store(address, session)
	defer fromContainers.Delete(address)
	stop := context.AfterFunc(r.Context(), func() { _ = conn.Close() })
	defer stop()
	flush := http.NewResponseController(w).Flush
	if flush() != nil {
		return
	}
	go func() {
		_, _ = io.Copy(conn, r.Body)
		if half, ok := conn.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		}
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

// Bridge runs in the container and passes connections to the daemon until in ends.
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
	pipe := &pipeConn{Reader: &closingReader{Reader: in, closed: closed}, Writer: out, close: func() error { return nil }}
	client, err := (&http.Transport{
		Protocols:   http2Only(),
		DialContext: func(context.Context, string, string) (net.Conn, error) { return pipe, nil },
	}).NewClientConn(ctx, "http", "daemon:80")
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

func forward(ctx context.Context, client *http.ClientConn, conn net.Conn) {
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
