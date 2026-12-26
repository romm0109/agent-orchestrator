package domain

import (
	"encoding/json"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// EnvReviewerCapabilities carries a reviewer's optional permissions to the hook
// that answers its permission prompts.
const EnvReviewerCapabilities = "AO_REVIEW_CAPABILITIES"

const (
	maxReviewerCommands     = 50
	maxReviewerCommandBytes = 500
)

// ReviewerCapabilities are the optional permissions of a reviewer. The zero
// value is the read-only reviewer: it reads code and posts its review.
type ReviewerCapabilities struct {
	// Commands are the exact commands the reviewer may run.
	Commands []string `json:"commands,omitempty"`
	// LiveTesting lets the reviewer run any command in its own checkout, with
	// its own port and browser.
	LiveTesting bool `json:"liveTesting,omitempty"`
	Web         bool `json:"web,omitempty"`
	MCP         bool `json:"mcp,omitempty"`
}

// IsZero reports whether c is the read-only reviewer.
func (c ReviewerCapabilities) IsZero() bool {
	return len(c.Commands) == 0 && !c.LiveTesting && !c.Web && !c.MCP
}

// NeedsCheckout reports whether the reviewer runs project code, which must not
// happen in the worker's checkout.
func (c ReviewerCapabilities) NeedsCheckout() bool {
	return len(c.Commands) > 0 || c.LiveTesting
}

// Encode writes c for EnvReviewerCapabilities.
func (c ReviewerCapabilities) Encode() string {
	raw, err := json.Marshal(c)
	if err != nil {
		return ""
	}
	return string(raw)
}

// DecodeReviewerCapabilities reads EnvReviewerCapabilities. Anything unreadable
// is the read-only reviewer.
func DecodeReviewerCapabilities(raw string) ReviewerCapabilities {
	var c ReviewerCapabilities
	if json.Unmarshal([]byte(raw), &c) != nil {
		return ReviewerCapabilities{}
	}
	return c
}

// Validate rejects a listed command that an agent's permission rules could
// read as more than that one command.
func (c ReviewerCapabilities) Validate() error {
	if len(c.Commands) > maxReviewerCommands {
		return errors.Errorf("commands: at most %d commands can be listed", maxReviewerCommands)
	}
	for i, command := range c.Commands {
		if err := validateReviewerCommand(command); err != nil {
			return errors.Errorf("commands[%d]: %w", i, err)
		}
	}
	return nil
}

func validateReviewerCommand(command string) error {
	if command == "" || strings.TrimSpace(command) != command {
		return errors.New("a command must not be blank or start or end with a space")
	}
	if len(command) > maxReviewerCommandBytes {
		return errors.Errorf("a command must not exceed %d bytes", maxReviewerCommandBytes)
	}
	for _, r := range command {
		if r < ' ' || r == 0x7f || strings.ContainsRune("*?;|&<>$`(){}[]\\,'\"#!~", r) {
			return errors.Errorf("%q contains %q; list one plain command, without quotes, wildcards or shell operators", command, r)
		}
	}
	fields := strings.Fields(command)
	if strings.Contains(fields[0], "=") {
		return errors.Errorf("%q must start with the program to run", command)
	}
	program := fields[0][strings.LastIndex(fields[0], "/")+1:]
	switch program {
	case "git", "gh", "glab", "ao", "sudo", "env":
		return errors.Errorf("%q is not allowed: a reviewer cannot be given %s", command, program)
	}
	return nil
}
