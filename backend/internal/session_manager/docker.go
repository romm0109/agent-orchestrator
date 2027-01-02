package sessionmanager

import (
	"context"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// DockerEngine runs the containers of Docker mode sessions.
type DockerEngine interface {
	Check(ctx context.Context) error
	Installed() error
	Open(ctx context.Context) error
	DiskFull(ctx context.Context) error
	Running(ctx context.Context, session domain.SessionID) (bool, error)
	RunningSessions(ctx context.Context) ([]domain.SessionID, error)
	UsedAt(session domain.SessionID) time.Time
	OutOfMemory(ctx context.Context, session domain.SessionID) (bool, error)
	Stop(ctx context.Context, session domain.SessionID) error
	RemoveLeftovers(ctx context.Context, keep func(domain.SessionID) bool) (int, error)
	Status(ctx context.Context, keep func(domain.SessionID) bool) (ports.DockerStatus, error)
	Clean(ctx context.Context, clean ports.DockerClean, keep func(domain.SessionID) bool) ([]ports.DockerRemovable, error)
	Supports(harness domain.AgentHarness) bool
	CheckAgent(ctx context.Context, harness domain.AgentHarness, env map[string]string) error
	Prepare(ctx context.Context, root string) error
	Remove(ctx context.Context, session domain.SessionID) error
	ContainerURL(url string) string
	UseLogin(session domain.SessionID, harness domain.AgentHarness, env map[string]string) error
	UseHostLogin(harness domain.AgentHarness, env map[string]string) error
	Setup(ctx context.Context, project domain.ProjectID) (*domain.DockerSetup, error)
	MissesSetup(ctx context.Context, session domain.SessionID) (bool, error)
	InstallPackages(ctx context.Context, root string) error
	BeginTry(session domain.SessionID, harness domain.AgentHarness, setup domain.DockerSetup) error
	RunTry(ctx context.Context, root string) (domain.DockerMemoryUse, error)
	EndTry(ctx context.Context, session domain.SessionID) error
	WarmReview(ctx context.Context, project domain.ProjectID, harness domain.AgentHarness, spec ports.DockerReviewSpec) error
	BeginReview(session domain.SessionID, harness domain.AgentHarness, spec ports.DockerReviewSpec) error
	StartApps(ctx context.Context, root string, apps []string) (ports.ContainerApps, error)
	StartServices(ctx context.Context, root string, reset bool) (ports.ContainerApps, error)
}

// SetDocker installs the engine for Docker mode sessions.
func (m *Manager) SetDocker(engine DockerEngine) { m.docker = engine }

func (m *Manager) checkDockerAgent(ctx context.Context, cfg ports.SpawnConfig, projectEnv map[string]string) error {
	if err := m.docker.Check(ctx); err != nil {
		return err
	}
	// The report is about the computer's own login, not an account of Orchestrator.
	if accounts, ok := m.agentAccounts.(codexAccountHomes); ok {
		if home, err := accounts.AccountHome(ctx, cfg.Harness, cfg.AgentAccountID); err == nil && home != "" {
			return nil
		}
	}
	return m.docker.CheckAgent(ctx, cfg.Harness, projectEnv)
}

func (m *Manager) usesDocker(id domain.SessionID) bool {
	return box.DockerAgent(m.dataDir, string(id)) != ""
}

// A try-out of a project's Docker setup looks like a worker but is no session.
func isDockerTry(id domain.SessionID) bool {
	return strings.HasPrefix(string(id), box.DockerTryPrefix)
}

// A container has ao but not ao-mcp.
func (m *Manager) dockerMCPServers(session string, servers []ports.ChatMCPServerConfig) []ports.ChatMCPServerConfig {
	if m.docker == nil || !m.usesDocker(domain.SessionID(session)) {
		return servers
	}
	executable, err := m.executable()
	if err != nil {
		return nil
	}
	local := func(server *ports.ChatMCPServerConfig) {
		server.URL = m.docker.ContainerURL(server.URL)
		if server.Type == "stdio" {
			server.Command, server.Args = executable, []string{"mcp"}
		}
		for key, value := range server.Env {
			server.Env[key] = m.docker.ContainerURL(value)
		}
	}
	for i := range servers {
		local(&servers[i])
		if servers[i].Relay != nil {
			local(servers[i].Relay)
		}
	}
	return servers
}

func (m *Manager) prepareDocker(ctx context.Context, project domain.ProjectRecord, id domain.SessionID, root string) error {
	if m.docker == nil {
		return ports.ErrDockerUnavailable
	}
	if isDockerTry(id) {
		return m.docker.Prepare(ctx, root)
	}
	harness := domain.AgentHarness(box.DockerAgent(m.dataDir, string(id)))
	if _, err := m.runtimeEnvChecked(id, domain.ProjectID(project.ID), "", project.Config.Env, "", harness); err != nil {
		return err
	}
	return m.docker.Prepare(ctx, root)
}
