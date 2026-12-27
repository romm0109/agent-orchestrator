package containerlink

import (
	"regexp"

	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// AgentCheck is what `ao container-check` reports from inside a container.
type AgentCheck struct {
	Version string                `json:"version"`
	Auth    ports.AgentAuthStatus `json:"auth"`
	Error   string                `json:"error,omitempty"`
}

var versionPattern = regexp.MustCompile(`\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?`)

// Version finds an agent's version in what its version command prints.
func Version(output string) string { return versionPattern.FindString(output) }
