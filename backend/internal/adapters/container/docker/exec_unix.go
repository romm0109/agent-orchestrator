//go:build !windows

package docker

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"syscall"

	"github.com/charmbracelet/x/term"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

// watchScript outlives docker exec, whose program keeps running when its client
// dies, and stops that program. Descriptor 3 ends when docker does.
const watchScript = `(cat <&3 >/dev/null; "$0" exec "$1" sh -c '
pid=$(cat "$0" 2>/dev/null) || exit 0
rm -f "$0"
kill -0 "$pid" 2>/dev/null && kill -TERM -- "-$pid" 2>/dev/null || exit 0
for i in 1 2 3 4 5 6 7 8 9 10; do kill -0 -- "-$pid" 2>/dev/null || exit 0; sleep 0.1; done
kill -KILL -- "-$pid"' "$2") >/dev/null 2>&1 &`

const enterScript = `echo $$ >"$0"; exec "$@"`

// Exec replaces this process with argv running in container. env holds docker's
// --env values.
func Exec(docker, container, dir string, env, argv []string) error {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return errors.Errorf("name the container program: %w", err)
	}
	pidFile := "/tmp/ao-exec-" + hex.EncodeToString(id)

	read, write, err := os.Pipe()
	if err != nil {
		return errors.Errorf("watch the container program: %w", err)
	}
	watch := aoprocess.Command("/bin/sh", "-c", watchScript, docker, container, pidFile)
	watch.Env = watchEnv()
	watch.ExtraFiles = []*os.File{read}
	watch.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := watch.Run(); err != nil {
		return errors.Errorf("watch the container program: %w", err)
	}
	_ = read.Close()
	held, err := syscall.Dup(int(write.Fd()))
	if err != nil {
		return errors.Errorf("watch the container program: %w", err)
	}
	_ = write.Close()

	args := []string{docker, "exec", "-i", "-w", dir}
	if term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) {
		args = append(args, "-t")
	}
	for _, value := range env {
		args = append(args, "-e", value)
	}
	args = append(append(args, container, "sh", "-c", enterScript, pidFile), argv...)
	err = syscall.Exec(docker, args, os.Environ()) //nolint:gosec // The daemon chose the program and its arguments.
	_ = syscall.Close(held)
	return errors.Errorf("start docker: %w", err)
}

func watchEnv() []string {
	var env []string
	for _, key := range []string{"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY", "XDG_RUNTIME_DIR"} {
		if value, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+value)
		}
	}
	return env
}
