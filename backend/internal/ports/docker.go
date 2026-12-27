package ports

import "github.com/aoagents/agent-orchestrator/backend/internal/errors"

var (
	// ErrDockerUnavailable reports that Docker is not installed or not running.
	ErrDockerUnavailable = errors.New("Docker is not running. Start Docker, then try again")
	// ErrDockerUnsupported refuses what Docker mode cannot do yet.
	ErrDockerUnsupported = errors.New("Docker mode runs only Claude Code and Codex workers in a Git project, and cannot fork, move, review, preview or change the agent of one yet")
)
