package daemon

import (
	"context"
	"log/slog"

	claudecodeagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/claudecode"
	codexagent "github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/codex"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/claudeacp"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/docker"
	"github.com/aoagents/agent-orchestrator/backend/internal/agentlaunch"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func newDockerEngine(ctx context.Context, cfg config.Config, log *slog.Logger) *docker.Engine {
	return docker.New(ctx, docker.Options{
		DataDir:    cfg.DataDir,
		Port:       cfg.Port,
		Executable: agentlaunch.Executable,
		AgentBinary: func(ctx context.Context, harness domain.AgentHarness) (string, error) {
			if harness == domain.HarnessCodex {
				return codexagent.New().ResolveBinary(ctx)
			}
			return claudecodeagent.New().ResolveBinary(ctx)
		},
		GitHubToken: (&ghTokenSource{}).Token,
		ACPRuntime:  claudeacp.RuntimeDir,
		Log:         log,
	})
}
