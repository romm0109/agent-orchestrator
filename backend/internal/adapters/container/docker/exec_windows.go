package docker

import "github.com/aoagents/agent-orchestrator/backend/internal/ports"

// Exec fails: Docker mode does not run on Windows.
func Exec(string, string, string, []string, []string) error { return ports.ErrDockerUnavailable }
