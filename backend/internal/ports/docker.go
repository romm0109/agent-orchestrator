package ports

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

var (
	// ErrDockerUnavailable reports that Docker is not installed or not running.
	ErrDockerUnavailable = errors.New("Docker is not running. Start Docker, then try again")
	// ErrDockerUnsupported refuses what Docker mode cannot do yet.
	ErrDockerUnsupported = errors.New("Docker mode runs only workers in a Git project, and cannot fork, move, review, preview or change the agent of one yet")
	// ErrDockerAgentNotReady reports an agent that cannot work in a container now.
	ErrDockerAgentNotReady = errors.New("this agent is not ready for Docker mode")
)

// DockerAgentState is whether an agent works in a container.
type DockerAgentState string

const (
	// DockerAgentReady is an agent that starts in a container and is signed in there.
	DockerAgentReady DockerAgentState = "ready"
	// DockerAgentUnconfirmed starts in a container but cannot report its sign-in.
	DockerAgentUnconfirmed DockerAgentState = "unconfirmed"
	// DockerAgentNeedsSignIn starts in a container but is not signed in there.
	DockerAgentNeedsSignIn DockerAgentState = "needs_sign_in"
	// DockerAgentFailed could not be installed or started this time.
	DockerAgentFailed DockerAgentState = "failed"
	// DockerAgentImpossible cannot work in a container.
	DockerAgentImpossible DockerAgentState = "not_possible"
)

// DockerAgent is one agent of this computer in the last report.
type DockerAgent struct {
	Agent   domain.AgentHarness `json:"agent"`
	State   DockerAgentState    `json:"state"`
	Reason  string              `json:"reason,omitempty"`
	Version string              `json:"version,omitempty"`
	// HostPrograms are programs of this computer that the agent's settings name.
	HostPrograms []string  `json:"hostPrograms,omitempty"`
	CheckedAt    time.Time `json:"checkedAt"`
}

// DockerAgentReport is the last sync, or the one running now.
type DockerAgentReport struct {
	Running bool
	// Pending are the agents a running sync has not finished.
	Pending []domain.AgentHarness
	Error   string
	Agents  []DockerAgent
}

// DockerAgents makes the agents of this computer work in containers.
type DockerAgents interface {
	SyncAgents(ctx context.Context, only []domain.AgentHarness) (DockerAgentReport, error)
	AgentReport() (DockerAgentReport, error)
	SignInCommand(ctx context.Context, harness domain.AgentHarness) ([]string, error)
}
