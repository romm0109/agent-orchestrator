package containerlink

import "github.com/aoagents/agent-orchestrator/backend/internal/ports"

// Exec replaces this process with argv running in container.
func Exec(string, string, string, []string, []string) error { return ports.ErrDockerUnavailable }
