package containerlink

import (
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// Forward runs in the container and passes connections on each "address=port" to
// that port of the container's loopback. An address another Forward already
// serves is left to it.
func Forward(ctx context.Context, routes []string) error {
	var group sync.WaitGroup
	for _, route := range routes {
		address, port, ok := strings.Cut(route, "=")
		if !ok {
			return errors.Errorf("%q is not address=port", route)
		}
		listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", address)
		if err != nil {
			continue
		}
		group.Go(func() {
			for {
				conn, err := listener.Accept()
				if err != nil {
					return
				}
				go join(ctx, conn, port)
			}
		})
	}
	group.Wait()
	return nil
}

func join(ctx context.Context, conn net.Conn, port string) {
	defer func() { _ = conn.Close() }()
	var app net.Conn
	for _, host := range []string{"127.0.0.1", "::1"} {
		var err error
		if app, err = (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(host, port)); err == nil {
			break
		}
	}
	if app == nil {
		return
	}
	defer func() { _ = app.Close() }()
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		pass(app, conn)
	}()
	pass(conn, app)
	<-sent
}

func pass(to, from net.Conn) {
	_, _ = io.Copy(to, from)
	if half, ok := to.(*net.TCPConn); ok {
		_ = half.CloseWrite()
	}
}
