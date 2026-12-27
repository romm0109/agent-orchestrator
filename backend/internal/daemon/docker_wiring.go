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
	"github.com/aoagents/agent-orchestrator/backend/internal/previewserver"
)

type dockerSetups interface {
	GetDockerSetup(ctx context.Context, id domain.ProjectID) (domain.DockerSetupRecord, error)
}

// containerPreviewReady opens the app of a Docker mode worker once it answers.
func containerPreviewReady(sessions previewExitSessions, log *slog.Logger) func(context.Context, domain.SessionID, previewserver.Status) {
	return func(ctx context.Context, id domain.SessionID, status previewserver.Status) {
		if status.TargetKind != previewserver.TargetApp || status.URL == "" {
			return
		}
		if _, err := sessions.SetPreview(ctx, id, status.URL); err != nil {
			log.Warn("open the app of a Docker mode worker", "session", id, "err", err)
		}
	}
}

func newDockerEngine(ctx context.Context, cfg config.Config, setups dockerSetups, projectEnv func(context.Context, domain.ProjectID) (map[string]string, error), log *slog.Logger) *docker.Engine {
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
		Setup: func(ctx context.Context, id domain.ProjectID) (*domain.DockerSetup, error) {
			record, err := setups.GetDockerSetup(ctx, id)
			return record.Approved, err
		},
		ProjectEnv:  projectEnv,
		GitHubToken: (&ghTokenSource{}).Token,
		ACPRuntime:  claudeacp.RuntimeDir,
		Log:         log,
	})
}
