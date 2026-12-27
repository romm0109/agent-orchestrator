package plugin

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const (
	maxOutput      = 30000
	commandCleanup = 3 * time.Second
)

// tail keeps the end of what a command prints.
type tail struct {
	mu      sync.Mutex
	data    []byte
	dropped bool
}

func (t *tail) Write(data []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.data = append(t.data, data...)
	if len(t.data) > 2*maxOutput {
		t.data, t.dropped = append([]byte(nil), t.data[len(t.data)-maxOutput:]...), true
	}
	return len(data), nil
}

func (t *tail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, dropped := t.data, t.dropped
	if len(data) > maxOutput {
		data, dropped = data[len(data)-maxOutput:], true
	}
	for len(data) > 0 && dropped && !utf8.RuneStart(data[0]) {
		data = data[1:]
	}
	text := strings.ToValidUTF8(string(data), "\uFFFD")
	if dropped {
		return "[earlier output left out]\n" + text
	}
	return text
}

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return aoprocess.CommandContext(ctx, "cmd.exe", "/d", "/s", "/c", command)
	}
	return aoprocess.CommandContext(ctx, "/bin/sh", "-c", command)
}

// runCommand runs a command in a worker's folder. A command that fails is a
// normal result; one that can't run or takes too long is an error.
func (s *Service) runCommand(ctx context.Context, id domain.SessionID, in pluginhost.RunInput) (pluginhost.RunResult, error) {
	var result pluginhost.RunResult
	session, ok, err := s.deps.Store.GetSession(ctx, id)
	if err != nil {
		return result, err
	}
	dir := session.Metadata.WorkspacePath
	if info, err := os.Stat(dir); !ok || dir == "" || err != nil || !info.IsDir() {
		return result, &pluginhost.CallError{Code: "WORKER_FOLDER_MISSING", Message: "the worker's folder is gone"}
	}
	env := pluginhost.Environment()
	if session.ProjectID != "" {
		project, found, err := s.deps.Store.GetProject(ctx, string(session.ProjectID))
		if err != nil {
			return result, err
		}
		if found {
			for key, value := range project.Config.Env {
				env = append(env, key+"="+value)
			}
		}
	}
	runCtx, cancel := context.WithTimeout(ctx, in.Limit())
	defer cancel()
	cmd := shellCommand(runCtx, in.Command)
	if box.DockerRoot(dir) != "" {
		argv, err := box.Enter(runCtx, dir, cmd.Args, env)
		if err != nil {
			return result, &pluginhost.CallError{Code: "COMMAND_NOT_STARTED", Message: "the worker's container could not start: " + err.Error()}
		}
		cmd = aoprocess.CommandContext(runCtx, argv[0], argv[1:]...)
	}
	aoprocess.ConfigureTreeCancellation(cmd)
	cmd.WaitDelay = commandCleanup
	cmd.Dir, cmd.Env = dir, env
	var output tail
	cmd.Stdout, cmd.Stderr = &output, &output
	err = cmd.Run()
	result.Output = output.String()
	if ctx.Err() != nil {
		return result, ctx.Err()
	}
	if runCtx.Err() != nil {
		return result, &pluginhost.CallError{Code: "STEP_TIMED_OUT", Message: fmt.Sprintf("the command took longer than %s", in.Limit())}
	}
	var exit *exec.ExitError
	switch {
	case err == nil, errors.Is(err, exec.ErrWaitDelay):
		result.OK = true
	case errors.As(err, &exit):
		result.ExitCode = exit.ExitCode()
	default:
		return result, &pluginhost.CallError{Code: "COMMAND_NOT_STARTED", Message: "the command could not start: " + err.Error()}
	}
	return result, nil
}
