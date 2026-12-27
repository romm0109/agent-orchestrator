package sessionmanager

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// DockerEngine runs the containers of Docker mode sessions.
type DockerEngine interface {
	Supports(harness domain.AgentHarness) bool
	Check(ctx context.Context) error
	Prepare(ctx context.Context, root string) error
	Remove(ctx context.Context, session domain.SessionID) error
	// ContainerURL is how a container reaches one of the daemon's own URLs.
	ContainerURL(url string) string
	UseLogin(session domain.SessionID, harness domain.AgentHarness, env map[string]string) error
	UseHostLogin(harness domain.AgentHarness, env map[string]string) error
}

// SetDocker installs the engine for Docker mode sessions.
func (m *Manager) SetDocker(engine DockerEngine) { m.docker = engine }

func (m *Manager) usesDocker(id domain.SessionID) bool {
	return box.DockerAgent(m.dataDir, string(id)) != ""
}

// dockerMCPServers points a Docker session's tool servers at the daemon as its
// container reaches it. The container has ao but not ao-mcp.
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

// prepareDocker starts the session's container before setup commands run in it.
func (m *Manager) prepareDocker(ctx context.Context, project domain.ProjectRecord, id domain.SessionID, root string) error {
	if m.docker == nil {
		return ports.ErrDockerUnavailable
	}
	harness := domain.AgentHarness(box.DockerAgent(m.dataDir, string(id)))
	if _, err := m.runtimeEnvChecked(id, domain.ProjectID(project.ID), "", project.Config.Env, "", harness); err != nil {
		return err
	}
	return m.docker.Prepare(ctx, root)
}
