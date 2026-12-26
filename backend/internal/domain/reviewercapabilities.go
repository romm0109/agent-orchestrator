package domain

import (
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// ReviewerCapabilities lists what a custom reviewer may do beyond reading the
// change. The zero value is the read-only reviewer.
type ReviewerCapabilities struct {
	Commands    []string `json:"commands,omitempty"`
	LiveTesting bool     `json:"liveTesting,omitempty"`
	Web         bool     `json:"web,omitempty"`
	MCP         bool     `json:"mcp,omitempty"`
}

// IsZero reports whether the reviewer is read-only.
func (c ReviewerCapabilities) IsZero() bool {
	return len(c.Commands) == 0 && !c.LiveTesting && !c.Web && !c.MCP
}

// Validate rejects an allowed command that is blank or spans lines.
func (c ReviewerCapabilities) Validate() error {
	for _, command := range c.Commands {
		if strings.TrimSpace(command) == "" {
			return errors.New("an allowed command is empty")
		}
		if strings.ContainsAny(command, "\r\n\x00") {
			return errors.Errorf("allowed command %q must be one line", command)
		}
	}
	return nil
}
