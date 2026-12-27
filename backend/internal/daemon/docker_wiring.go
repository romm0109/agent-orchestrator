package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/registry"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/claudeacp"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/docker"
	"github.com/aoagents/agent-orchestrator/backend/internal/agentlaunch"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

func newDockerEngine(ctx context.Context, cfg config.Config, log *slog.Logger) *docker.Engine {
	agents := map[domain.AgentHarness]ports.Agent{}
	for _, agent := range registry.Harnessed() {
		agents[agent.Harness] = agent.Agent
	}
	return docker.New(ctx, docker.Options{
		DataDir:    cfg.DataDir,
		Port:       cfg.Port,
		Executable: agentlaunch.Executable,
		AgentBinary: func(ctx context.Context, harness domain.AgentHarness) (string, error) {
			if resolver, ok := agents[harness].(ports.AgentBinaryResolver); ok {
				return resolver.ResolveBinary(ctx)
			}
			return "", ports.ErrAgentBinaryNotFound
		},
		AgentAuth: func(ctx context.Context, harness domain.AgentHarness) ports.AgentAuthStatus {
			ctx, cancel := context.WithTimeout(ports.WithAgentAuthDataDir(ctx, cfg.DataDir), 30*time.Second)
			defer cancel()
			checker, ok := agents[harness].(ports.AgentAuthChecker)
			if !ok {
				return ports.AgentAuthStatusUnknown
			}
			status, err := checker.AuthStatus(ctx)
			if err != nil {
				return ports.AgentAuthStatusUnknown
			}
			return status
		},
		GitHubToken: (&ghTokenSource{}).Token,
		ACPRuntime:  claudeacp.RuntimeDir,
		Log:         log,
	})
}
