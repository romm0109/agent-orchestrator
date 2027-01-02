package sessionmanager

import (
	"context"
	"fmt"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// dockerCloneWorkspace removes the clones and refs of throwaway containers.
type dockerCloneWorkspace interface {
	DiscardDockerClones(ctx context.Context, project domain.ProjectID, pattern string, sources []string)
}

func (m *Manager) discardDockerClones(ctx context.Context, project domain.ProjectRecord, pattern string) error {
	sources := []string{project.Path}
	repos, err := m.workspaceReposFor(ctx, project)
	if err != nil {
		return errors.Errorf("list the project's repositories: %w", err)
	}
	for _, repo := range repos {
		sources = append(sources, repo.SourcePathUnder(project.Path))
	}
	if workspace, ok := m.workspace.(dockerCloneWorkspace); ok {
		workspace.DiscardDockerClones(ctx, domain.ProjectID(project.ID), pattern, sources)
	}
	return nil
}

// DockerProjectEnv returns the variables a project gives its sessions.
func (m *Manager) DockerProjectEnv(ctx context.Context, id domain.ProjectID) (map[string]string, error) {
	project, err := m.loadProject(ctx, id)
	return project.Config.Env, err
}

func projectUsesDocker(cfg ports.SpawnConfig, project domain.ProjectRecord) bool {
	return project.Config.DockerMode && !cfg.Worktree && !cfg.Walled && cfg.Kind == domain.KindWorker &&
		cfg.Fork == nil && cfg.Transfer == nil && !cfg.MovedHere && project.Kind.WithDefault() != domain.ProjectKindScratch
}

// TryDockerSetup runs setup in a throwaway clone and container that look like a
// new worker's, without its logins. It returns the most memory it used.
func (m *Manager) TryDockerSetup(ctx context.Context, projectID domain.ProjectID, id domain.SessionID, setup domain.DockerSetup) (used domain.DockerMemoryUse, err error) {
	project, err := m.loadProject(ctx, projectID)
	if err != nil {
		return used, err
	}
	if m.docker == nil || project.ID == "" || project.Kind.WithDefault() == domain.ProjectKindScratch {
		return used, ports.ErrDockerUnsupported
	}
	if err := m.docker.Check(ctx); err != nil {
		return used, err
	}
	harness := project.Config.Worker.Harness
	if !m.docker.Supports(harness) {
		harness = domain.HarnessClaudeCode
	}
	if err := m.discardDockerClones(ctx, project, box.DockerTryPrefix+"*"); err != nil {
		return used, err
	}
	if err := m.docker.BeginTry(id, harness, setup); err != nil {
		return used, err
	}
	defer func() {
		if endErr := m.docker.EndTry(context.WithoutCancel(ctx), id); endErr != nil {
			m.logger.Warn("remove a Docker setup's try-out", "projectID", projectID, "error", endErr)
		}
		if discardErr := m.discardDockerClones(context.WithoutCancel(ctx), project, box.DockerTryPrefix+"*"); discardErr != nil {
			m.logger.Warn("remove a Docker setup's try-out", "projectID", projectID, "error", discardErr)
		}
	}()
	ws, _, err := m.createSessionWorkspace(ctx, project, ports.SpawnConfig{ProjectID: projectID, Kind: domain.KindWorker}, id, string(id), nil)
	if err != nil {
		return used, err
	}
	if err := m.provisionWorkspaceWith(ctx, project, id, ws.Path, attributionDecided, ""); err != nil {
		return used, err
	}
	return m.docker.RunTry(ctx, box.DockerRoot(ws.Path))
}

// dockerSetupPrompt tells a Docker worker what its container can run.
func (m *Manager) dockerSetupPrompt(ctx context.Context, project domain.ProjectID, id domain.SessionID) string {
	if m.docker == nil || !m.usesDocker(id) {
		return ""
	}
	var out strings.Builder
	out.WriteString("## Your container\n\nYou run in your own Docker container, a Linux computer with its own ports, so other workers cannot get in your way. Docker itself is not available in it.")
	out.WriteString(m.dockerLimitsNote(ctx, project))
	if box.NoSetup(m.dataDir, string(id)) {
		out.WriteString(" The project's setup is left out of it; a try-out runs one in a container of its own.")
		return out.String()
	}
	setup, err := m.docker.Setup(ctx, project)
	if err != nil || setup == nil {
		out.WriteString(" The project has no approved Docker setup yet, so its tools and services may be missing and its app cannot be shown. Work without them. Once the user approves one, you get it between two of your turns; `ao docker setup show` says what it has.")
		return out.String()
	}
	out.WriteString(" It has the project's approved setup:\n\n")
	for _, app := range setup.Apps {
		fmt.Fprintf(&out, "- App `%s` on port %d: `%s`\n", app.Name, app.Port, oneLine(app.Run))
	}
	for _, service := range setup.Services {
		fmt.Fprintf(&out, "- Service `%s` (`%s`)", service.Name, service.Image)
		if service.Port != 0 {
			fmt.Fprintf(&out, " at `localhost:%d`", service.Port)
		}
		out.WriteString("\n")
	}
	for _, command := range setup.Test {
		fmt.Fprintf(&out, "- Tests: `%s`\n", oneLine(command))
	}
	if len(setup.Folders) > 0 {
		fmt.Fprintf(&out, "- Kept inside the container: `%s`. Empty these folders instead of removing them.\n", strings.Join(setup.Folders, "`, `"))
	}
	if len(setup.Apps) > 0 {
		out.WriteString("\n`ao preview start` starts the services, loads the sample data and starts every app. Use it instead of `.ao/launch.json`. It prints the address the user and `ao browser` can open; your container's own `localhost` ports are not theirs. Run it when the user asks to see or try the feature, and it opens beside this chat. When you finish a feature with something to see, offer to show it, but do not open it unasked. If it does not start, say in plain words what is wrong and fix it.")
	}
	if len(setup.Services)+len(setup.Data) > 0 {
		out.WriteString("\nThe services are not running yet. Before tests that need them, run `ao docker services`; `ao docker services --reset` loads fresh sample data.")
	}
	out.WriteString("\nIf the setup itself has to change, read `commands/docker.md` and propose the change. Only the user can approve it.")
	return out.String()
}

func (m *Manager) dockerLimitsNote(ctx context.Context, id domain.ProjectID) string {
	project, err := m.loadProject(ctx, id)
	limits := project.Config.DockerLimits()
	if err != nil || limits == (domain.DockerLimits{}) {
		return ""
	}
	var parts []string
	if limits.MemoryGB > 0 {
		parts = append(parts, fmt.Sprintf("%d GB of memory", limits.MemoryGB))
	}
	if limits.CPUs > 0 {
		parts = append(parts, fmt.Sprintf("%d CPU cores", limits.CPUs))
	}
	note := " It may use up to " + strings.Join(parts, " and ") + ", although tools see everything the computer has, so give builds and tests few enough parallel jobs to fit."
	if limits.MemoryGB > 0 {
		note += " A program that needs more memory is stopped (`Killed`, exit code 137): run it again with fewer jobs. If it still does not fit, tell the user, who can raise the limit in the project's settings, under How to run your workspace."
	}
	return note
}

func oneLine(command string) string { return strings.Join(strings.Fields(command), " ") }
