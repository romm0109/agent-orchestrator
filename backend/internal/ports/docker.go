package ports

import "github.com/aoagents/agent-orchestrator/backend/internal/errors"

var (
	// ErrDockerUnavailable reports that Docker is not installed or not running.
	ErrDockerUnavailable = errors.New("Docker is not running. Start Docker, then try again")
	// ErrDockerUnsupported refuses what Docker mode cannot do yet.
	ErrDockerUnsupported = errors.New("Docker mode runs only Claude Code and Codex workers in a Git project, and cannot fork, move, review or change the agent of one yet")
	// ErrDockerNoSetup reports that the container has no approved setup to run.
	ErrDockerNoSetup = errors.New("this worker's container has no approved setup. Write one with `ao docker setup write`; a worker that already runs gets it after a restart")
	// ErrDockerNoApp reports an app that the setup does not have.
	ErrDockerNoApp = errors.New("the setup has no such app")
	// ErrDockerSetupFailed reports that a command of the setup failed.
	ErrDockerSetupFailed = errors.New("the project's Docker setup failed")
)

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
