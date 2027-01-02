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
	// ErrDockerNotInstalled reports that this computer has no Docker.
	ErrDockerNotInstalled error = dockerNotInstalled{}
	// ErrDockerDiskFull reports that no new container can start.
	ErrDockerDiskFull = errors.New("the disk is nearly full")
	// ErrDockerWaiting reports a worker that starts by itself later.
	ErrDockerWaiting = errors.New("this worker waits for its container. It starts by itself")
	// ErrDockerUnsupported refuses what Docker mode cannot do yet.
	ErrDockerUnsupported = errors.New("Docker mode runs only workers in a Git project, and cannot fork, move or change the agent of one yet")
	// ErrDockerNoSetup reports that the container has no approved setup to run.
	ErrDockerNoSetup = errors.New("this worker's container has no approved setup. The user can have one written and approve it in the project's settings, under How to run your workspace; workers that already run then get it by themselves")
	// ErrDockerSetupLater reports a worker whose container is older than the approved setup.
	ErrDockerSetupLater = errors.New("this worker started before the setup was approved, and it is still working. It gets the setup by itself when its turn ends; try again then")
	// ErrDockerNoApp reports an app that the setup does not have.
	ErrDockerNoApp = errors.New("the setup has no such app")
	// ErrDockerSetupFailed reports that a command of the setup failed.
	ErrDockerSetupFailed = errors.New("the project's Docker setup failed")
	// ErrDockerAgentNotReady reports an agent that cannot work in a container now.
	ErrDockerAgentNotReady = errors.New("this agent is not ready for Docker mode")
)

// DockerInstallURL is where people get Docker.
const DockerInstallURL = "https://docs.docker.com/get-started/get-docker/"

type dockerNotInstalled struct{}

func (dockerNotInstalled) Error() string {
	return "Docker is not installed. Get it from " + DockerInstallURL
}

func (dockerNotInstalled) Unwrap() error { return ErrDockerUnavailable }

// What a clean-up can remove.
const (
	DockerLeftovers = "leftovers"
	DockerImages    = "images"
	DockerRuntimes  = "runtimes"
	DockerLogins    = "logins"
)

// DockerRemovable is one kind of files that a clean-up can remove.
type DockerRemovable struct {
	Kind  string `json:"kind" enum:"leftovers,images,runtimes,logins" description:"leftovers: containers and data of workers that are gone. images: images that no worker uses. runtimes: old copies of Orchestrator for containers. logins: copied logins that no running container uses."`
	Count int    `json:"count"`
	Bytes int64  `json:"bytes,omitempty"`
}

// DockerContainer is the container of a Docker mode worker.
type DockerContainer struct {
	SessionID string `json:"sessionId"`
	State     string `json:"state"`
}

// DockerStatus is what Docker mode uses on this computer.
type DockerStatus struct {
	Installed   bool              `json:"installed"`
	Running     bool              `json:"running"`
	Error       string            `json:"error,omitempty"`
	InstallURL  string            `json:"installUrl,omitempty" description:"Set when Docker is not installed."`
	MemoryBytes int64             `json:"memoryBytes,omitempty" description:"The memory that Docker can use."`
	UsedMemory  int64             `json:"usedMemoryBytes,omitempty" description:"The memory that the workers' containers use now."`
	FreeBytes   int64             `json:"freeBytes,omitempty" description:"The free space of the disk that Docker mode uses."`
	DiskLow     bool              `json:"diskLow" description:"Whether too little space is free to start a new container."`
	Containers  []DockerContainer `json:"containers"`
	Removable   []DockerRemovable `json:"removable"`
}

// DockerClean says what a clean-up removes besides leftovers, old images and old copies of Orchestrator.
type DockerClean struct {
	// Images also removes recent images; the next worker builds them again.
	Images bool
	Logins bool
}

// The states of a Docker worker's app.
const (
	ContainerAppStopped  = "stopped"
	ContainerAppStarting = "starting"
	ContainerAppReady    = "ready"
	ContainerAppFailed   = "failed"
)

// ContainerApp is one app of a Docker mode worker.
type ContainerApp struct {
	Name  string
	Kind  string
	State string
	// URL is the app's address on this computer.
	URL  string
	Port int
	Log  string
}

// ContainerApps is what runs of a Docker mode worker's setup.
type ContainerApps struct {
	State string
	// Step names what a start is doing.
	Step  string
	Error string
	Log   string
	Apps  []ContainerApp
}

// DockerSetupError is a failed step of a setup, with the end of its output.
type DockerSetupError struct {
	Step string
	Log  string
	Err  error
}

func (e *DockerSetupError) Error() string {
	message := ErrDockerSetupFailed.Error() + ", " + e.Step + ": " + e.Err.Error()
	if e.Log != "" {
		message += "\n" + e.Log
	}
	return message
}

func (e *DockerSetupError) Unwrap() []error { return []error{ErrDockerSetupFailed, e.Err} }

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
	Agent     domain.AgentHarness `json:"agent"`
	State     DockerAgentState    `json:"state" enum:"ready,unconfirmed,needs_sign_in,failed,not_possible"`
	CanSignIn bool                `json:"canSignIn,omitempty" description:"Whether the agent can be signed in for containers only."`
	Reason    string              `json:"reason,omitempty"`
	Version   string              `json:"version,omitempty"`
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

// DockerReviewSpec is what one reviewer's container is for.
type DockerReviewSpec struct {
	// RunsCode gives it the project's setup.
	RunsCode bool
	// Browser gives it a browser to test the app in.
	Browser bool
	// Folders are the agent's own folders for this reviewer.
	Folders []string
}

// DockerReview asks for a container for one review of a Docker mode worker.
type DockerReview struct {
	DockerReviewSpec
	ID        domain.SessionID
	WorkerID  domain.SessionID
	ProjectID domain.ProjectID
	Harness   domain.AgentHarness
	Env       map[string]string
	// Commits maps a repository's folder in the project, "." for the main one,
	// to the commits it needs. The first is checked out.
	Commits map[string][]string
}

// DockerReviewer is a reviewer's container once it runs.
type DockerReviewer struct {
	// Root is the container's own clone.
	Root string
	// Env points the reviewer's agent at its login in the container.
	Env map[string]string
	// Missing are the wanted commits that the clone does not have.
	Missing []string
}

// GitLoginEnv are the variables that can hold a Git, GitHub or GitLab login.
var GitLoginEnv = []string{
	"SSH_AUTH_SOCK", "GIT_ASKPASS", "SSH_ASKPASS", "GH_TOKEN", "GH_ENTERPRISE_TOKEN",
	"GITHUB_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GITHUB_PAT", "AO_GITHUB_TOKEN", "COPILOT_GITHUB_TOKEN",
	"GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "GLAB_TOKEN", "OAUTH_TOKEN", "AO_GITLAB_TOKEN", "AO_GITLAB_HOST_TOKENS", "CI_JOB_TOKEN",
}
