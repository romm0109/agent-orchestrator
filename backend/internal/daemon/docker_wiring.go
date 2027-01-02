package daemon

import (
	"context"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/agent/registry"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/chatdriver/claudeacp"
	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/docker"
	"github.com/aoagents/agent-orchestrator/backend/internal/agentlaunch"
	"github.com/aoagents/agent-orchestrator/backend/internal/browserruntime"
	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/previewserver"
	shelltermsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/shellterm"
)

type dockerSetups interface {
	GetDockerSetup(ctx context.Context, id domain.ProjectID) (domain.DockerSetupRecord, error)
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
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
		Setup: func(ctx context.Context, id domain.ProjectID) (*domain.DockerSetup, error) {
			record, err := setups.GetDockerSetup(ctx, id)
			return record.Approved, err
		},
		ProjectEnv: projectEnv,
		Limits: func(ctx context.Context, id domain.ProjectID) (domain.DockerLimits, error) {
			project, _, err := setups.GetProject(ctx, string(id))
			return project.Config.DockerLimits(), err
		},
		GitHubToken:  (&ghTokenSource{}).Token,
		GitLabLogins: gitLabLogins(cfg.GitLab),
		ACPRuntime:   claudeacp.RuntimeDir,
		Log:          log,
	})
}

// setupApps gives a worker that started before the approval its setup before anything starts in it.
type setupApps struct {
	*docker.Engine
	take func(context.Context, domain.SessionID) error
}

func (s setupApps) StartApps(ctx context.Context, root string, apps []string) (ports.ContainerApps, error) {
	if err := s.take(ctx, domain.SessionID(filepath.Base(root))); err != nil {
		return ports.ContainerApps{}, err
	}
	return s.Engine.StartApps(ctx, root, apps)
}

func (s setupApps) StartServices(ctx context.Context, root string, reset bool) (ports.ContainerApps, error) {
	if err := s.take(ctx, domain.SessionID(filepath.Base(root))); err != nil {
		return ports.ContainerApps{}, err
	}
	return s.Engine.StartServices(ctx, root, reset)
}

// appViews keeps the container on while a paired computer shows its app.
type appViews struct{ at sync.Map }

const appViewFor = time.Minute

func (v *appViews) saw(id domain.SessionID) { v.at.Store(id, time.Now()) }

func (v *appViews) or(open func(context.Context, domain.SessionID) bool) func(context.Context, domain.SessionID) bool {
	return func(ctx context.Context, id domain.SessionID) bool {
		at, _ := v.at.Load(id)
		seen, _ := at.(time.Time)
		return time.Since(seen) < appViewFor || open(ctx, id)
	}
}

type sessionBrowser interface {
	Status() browserruntime.Status
	Execute(ctx context.Context, sessionID domain.SessionID, action string, args map[string]interface{}) (browserruntime.Result, error)
}

// containerAppOpen reports that the session's browser shows an app of its container.
func containerAppOpen(engine *docker.Engine, browser sessionBrowser) func(context.Context, domain.SessionID) bool {
	return func(ctx context.Context, id domain.SessionID) bool {
		if !browser.Status().Connected {
			return false
		}
		apps, err := engine.Apps(ctx, id)
		if err != nil {
			return false
		}
		hosts := map[string]bool{}
		for _, app := range apps.Apps {
			if address, err := url.Parse(app.URL); err == nil && address.Port() != "" {
				hosts[address.Port()] = true
			}
		}
		if len(hosts) == 0 {
			return false
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		result, err := browser.Execute(ctx, id, "tabs", nil)
		if err != nil {
			var refused browserruntime.CommandError
			return !errors.As(err, &refused) && !errors.Is(err, browserruntime.ErrUnavailable)
		}
		value, _ := result.Value.(map[string]any)
		tabs, _ := value["tabs"].([]any)
		for _, tab := range tabs {
			fields, _ := tab.(map[string]any)
			address, _ := fields["url"].(string)
			if open, err := url.Parse(address); err == nil && hosts[open.Port()] {
				return true
			}
		}
		return false
	}
}

// firstDockerSync prepares the agents when no sync ever ran.
func firstDockerSync(ctx context.Context, agents ports.DockerAgents, log *slog.Logger) {
	report, err := agents.AgentReport()
	if err == nil && (report.Running || len(report.Agents) > 0) {
		return
	}
	syncDockerAgents(ctx, agents, log)
}

func syncDockerAgents(ctx context.Context, agents ports.DockerAgents, log *slog.Logger) {
	if _, err := agents.SyncAgents(ctx, nil); err != nil {
		log.Warn("prepare the agents for Docker mode", "err", err)
	}
}

func dockerSignInTerminal(cfg config.Config, terminals *shelltermsvc.Service) func(context.Context, domain.AgentHarness) (shelltermsvc.ShellTerminal, error) {
	return func(ctx context.Context, agent domain.AgentHarness) (shelltermsvc.ShellTerminal, error) {
		ao, err := os.Executable()
		if err != nil {
			return shelltermsvc.ShellTerminal{}, errors.Errorf("find the ao program: %w", err)
		}
		return terminals.OpenCommandTerminal(ctx, shelltermsvc.OpenCommandTerminalInput{
			Owner: "docker-sign-in", HideFromList: true, Title: "Sign in for Docker",
			Argv: []string{ao, "docker", "agents", "login", string(agent)},
			Env:  map[string]string{"AO_DATA_DIR": cfg.DataDir, "AO_RUN_FILE": cfg.RunFilePath},
		})
	}
}
