package previewserver

import (
	"context"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	// Shorter than a request's time limit: a longer start goes on without the request.
	containerStartWait   = 45 * time.Second
	containerStatusLimit = 20 * time.Second
	containerPollDelay   = time.Second
)

// Containers runs the apps of Docker mode workers.
type Containers interface {
	Owns(session domain.SessionID) bool
	StartApps(ctx context.Context, root string, apps []string) (ports.ContainerApps, error)
	StopApps(ctx context.Context, session domain.SessionID) error
	Apps(ctx context.Context, session domain.SessionID) (ports.ContainerApps, error)
}

// SetContainers installs what runs the apps of Docker mode workers. ready hears
// of a start that finished after its request ended.
func (m *Manager) SetContainers(containers Containers, ready func(context.Context, domain.SessionID, Status)) {
	m.containers, m.onContainerReady = containers, ready
}

func (m *Manager) inContainer(session domain.SessionID) bool {
	return m.containers != nil && m.containers.Owns(session)
}

func (m *Manager) startContainerApps(ctx context.Context, session domain.SessionID, root, app string) (Status, error) {
	if m.containers == nil {
		return stoppedStatus(session), Error{Code: "DOCKER_UNAVAILABLE", Message: ports.ErrDockerUnavailable.Error()}
	}
	var apps []string
	if app = strings.TrimSpace(app); app != "" {
		apps = []string{app}
	}
	waitCtx, cancel := context.WithTimeout(ctx, containerStartWait)
	defer cancel()
	running, err := m.containers.StartApps(waitCtx, root, apps)
	if err != nil {
		return m.containerStatus(session, app), containerError(err)
	}
	status := containerAppsStatus(session, app, running)
	if status.State == StateStarting {
		go m.waitForContainer(context.WithoutCancel(ctx), session, app)
	}
	return status, nil
}

func containerError(err error) error {
	code := "PREVIEW_START_FAILED"
	switch {
	case errors.Is(err, ports.ErrDockerNoSetup):
		code = "DOCKER_NO_SETUP"
	case errors.Is(err, ports.ErrDockerSetupLater):
		code = "DOCKER_SETUP_LATER"
	case errors.Is(err, ports.ErrDockerNoApp):
		code = "PREVIEW_CONFIGURATION_NOT_FOUND"
	case errors.Is(err, ports.ErrDockerUnavailable):
		code = "DOCKER_UNAVAILABLE"
	}
	return serviceError(code, err.Error())
}

func (m *Manager) waitForContainer(ctx context.Context, session domain.SessionID, app string) {
	for {
		time.Sleep(containerPollDelay)
		status := m.containerStatus(session, app)
		if status.State == StateStarting {
			continue
		}
		if status.State == StateReady && m.onContainerReady != nil {
			m.onContainerReady(ctx, session, status)
		}
		return
	}
}

func (m *Manager) containerStatus(session domain.SessionID, app string) Status {
	ctx, cancel := context.WithTimeout(context.Background(), containerStatusLimit)
	defer cancel()
	running, err := m.containers.Apps(ctx, session)
	status := containerAppsStatus(session, app, running)
	if err != nil {
		status.State, status.Error = StateFailed, err.Error()
	}
	return status
}

// The status names one app: the one asked for, or the first that opens in a browser.
func containerAppsStatus(session domain.SessionID, name string, running ports.ContainerApps) Status {
	status := Status{SessionID: session, State: State(running.State), Error: running.Error, Step: running.Step, Logs: logLines(running.Log), Apps: running.Apps}
	var main *ports.ContainerApp
	for i := range running.Apps {
		app := &running.Apps[i]
		if name == app.Name || name == "" && (main == nil || main.Kind != string(TargetApp) && app.Kind == string(TargetApp)) {
			main = app
		}
	}
	if main == nil {
		return status
	}
	status.Configuration, status.TargetKind, status.URL, status.Port = main.Name, TargetKind(main.Kind), main.URL, main.Port
	if running.Error != "" {
		return status
	}
	for _, app := range running.Apps {
		if app.State == ports.ContainerAppFailed {
			status.Error = app.Name + " stopped"
			status.Logs = logLines(app.Log)
			return status
		}
	}
	status.Logs = logLines(main.Log)
	return status
}

func logLines(log string) []string {
	if log == "" {
		return []string{}
	}
	lines := strings.Split(log, "\n")
	return lines[max(0, len(lines)-statusLogLines):]
}
