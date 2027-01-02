// Package dockersetup owns a project's Docker setup: what an agent proposes, how
// its try-out went, and what the user approved.
package dockersetup

import (
	"context"
	"encoding/hex"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	sessionmanager "github.com/aoagents/agent-orchestrator/backend/internal/session_manager"
)

const (
	tryTimeout = time.Hour
	// Docker's memory also has to hold the builds and the system itself.
	memoryReserve = 1 << 30
	// The try-out runs no agent.
	agentMemory = 1 << 30
)

type store interface {
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	GetDockerSetup(ctx context.Context, id domain.ProjectID) (domain.DockerSetupRecord, error)
	ProposeDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup, by domain.SessionID, at time.Time) error
	ApproveDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup, at time.Time) (bool, error)
	DeclineDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup) (bool, error)
	SaveDockerTry(ctx context.Context, id domain.ProjectID, try domain.DockerTry) error
}

type engine interface {
	TryStep(session domain.SessionID) string
	Memory(ctx context.Context) int64
	StartServices(ctx context.Context, root string, reset bool) (ports.ContainerApps, error)
}

type tryRunner interface {
	DockerStatus(ctx context.Context) (ports.DockerStatus, error)
	CleanDocker(ctx context.Context, clean ports.DockerClean) ([]ports.DockerRemovable, error)
	UseWorktreeInstead(ctx context.Context, id domain.SessionID) error
	StartDockerReview(ctx context.Context, id domain.SessionID) (ports.ContainerApps, error)
	TryDockerSetup(ctx context.Context, project domain.ProjectID, id domain.SessionID, setup domain.DockerSetup) (domain.DockerMemoryUse, error)
}

type sessions interface {
	Get(ctx context.Context, id domain.SessionID) (domain.Session, error)
	Spawn(ctx context.Context, cfg ports.SpawnConfig) (domain.Session, int, int, error)
}

// Deps is what the service needs from the daemon.
type Deps struct {
	Store    store
	Engine   engine
	Runner   tryRunner
	Sessions sessions
	Log      *slog.Logger
}

type running struct {
	session domain.SessionID
	try     domain.DockerTry
}

// Service is the project Docker setup use cases.
type Service struct {
	deps Deps
	ctx  context.Context
	mu   sync.Mutex
	runs map[domain.ProjectID]running
}

// New returns a service whose try-outs end with ctx.
func New(ctx context.Context, deps Deps) *Service {
	return &Service{deps: deps, ctx: ctx, runs: map[domain.ProjectID]running{}}
}

// Status is a project's setup as a person sees it.
type Status struct {
	domain.DockerSetupRecord
	Enabled bool
	// SuggestedWorkers is how many workers fit in Docker's memory; 0 is unknown or that the project has a limit that fits.
	SuggestedWorkers int
}

func (s *Service) project(ctx context.Context, id domain.ProjectID) (domain.ProjectRecord, error) {
	project, ok, err := s.deps.Store.GetProject(ctx, string(id))
	if err != nil {
		return project, err
	}
	if !ok || !project.ArchivedAt.IsZero() {
		return project, apierr.NotFound("PROJECT_NOT_FOUND", "Unknown project")
	}
	return project, nil
}

// Get returns the project's setup, with a try-out in progress.
func (s *Service) Get(ctx context.Context, id domain.ProjectID) (Status, error) {
	project, err := s.project(ctx, id)
	if err != nil {
		return Status{}, err
	}
	record, err := s.deps.Store.GetDockerSetup(ctx, id)
	if err != nil {
		return Status{}, err
	}
	status := Status{DockerSetupRecord: record, Enabled: project.Config.DockerMode}
	s.mu.Lock()
	run, busy := s.runs[id]
	s.mu.Unlock()
	if busy {
		run.try.Step = s.deps.Engine.TryStep(run.session)
		status.Try = &run.try
		return status, nil
	}
	limited := project.Config.DockerMemoryGB > 0
	if each := workerMemory(project.Config, record); each > 0 && (limited || project.Config.MaxWorkers == 0) {
		if total := s.deps.Engine.Memory(ctx); total > 0 {
			fit := max(1, int((total-memoryReserve)/each))
			if project.Config.MaxWorkers == 0 || project.Config.MaxWorkers > fit {
				status.SuggestedWorkers = fit
			}
		}
	}
	return status, nil
}

// workerMemory is the memory to plan for each worker, or 0 when it is not known.
func workerMemory(config domain.ProjectConfig, record domain.DockerSetupRecord) int64 {
	var used, services int64
	if try := record.Try; try != nil && try.State == domain.DockerTryPassed {
		used, services = try.MemoryBytes, try.ServiceBytes
	}
	limit := config.DockerLimits().MemoryBytes()
	switch {
	case limit == 0 && used == 0:
		return 0
	case limit == 0:
		return used + agentMemory
	case record.Approved == nil || len(record.Approved.Services) == 0:
		return limit
	case services == 0:
		// A try-out from before the services were measured on their own.
		services = used
	}
	if services == 0 {
		return 0
	}
	return limit + services
}

// Usage reports what Docker mode uses on this computer.
func (s *Service) Usage(ctx context.Context) (ports.DockerStatus, error) {
	status, err := s.deps.Runner.DockerStatus(ctx)
	return status, dockerError(err)
}

// Clean removes what no worker uses any more.
func (s *Service) Clean(ctx context.Context, clean ports.DockerClean) ([]ports.DockerRemovable, error) {
	removed, err := s.deps.Runner.CleanDocker(ctx, clean)
	return removed, dockerError(err)
}

// UseWorktree starts a worker that waits for its container in a worktree instead.
func (s *Service) UseWorktree(ctx context.Context, id domain.SessionID) (domain.Session, error) {
	if err := s.deps.Runner.UseWorktreeInstead(ctx, id); err != nil {
		return domain.Session{}, dockerError(err)
	}
	return s.deps.Sessions.Get(ctx, id)
}

func parse(data []byte) (domain.DockerSetup, error) {
	setup, err := domain.ParseDockerSetup(data)
	if err != nil {
		return setup, apierr.Invalid("DOCKER_SETUP_INVALID", err.Error(), nil)
	}
	return setup, nil
}

// Try starts a try-out of a setup in a throwaway container. Get reports it.
func (s *Service) Try(ctx context.Context, id domain.ProjectID, data []byte) (domain.DockerTry, error) {
	setup, err := parse(data)
	if err != nil {
		return domain.DockerTry{}, err
	}
	if _, err := s.project(ctx, id); err != nil {
		return domain.DockerTry{}, err
	}
	random := make([]byte, 4)
	for i := range random {
		random[i] = byte(rand.IntN(256)) //nolint:gosec // It only names a folder.
	}
	run := running{
		session: domain.SessionID(box.DockerTryPrefix + hex.EncodeToString(random)),
		try:     domain.DockerTry{Digest: setup.Digest(), State: domain.DockerTryRunning, StartedAt: time.Now().UTC()},
	}
	s.mu.Lock()
	_, busy := s.runs[id]
	if !busy {
		s.runs[id] = run
	}
	s.mu.Unlock()
	if busy {
		return domain.DockerTry{}, apierr.Conflict("DOCKER_TRY_RUNNING", "A setup of this project is already being tried. Wait for it to finish", nil)
	}
	go s.runTry(id, run, setup)
	return run.try, nil
}

func (s *Service) runTry(id domain.ProjectID, run running, setup domain.DockerSetup) {
	ctx, cancel := context.WithTimeout(s.ctx, tryTimeout)
	defer cancel()
	used, err := s.deps.Runner.TryDockerSetup(ctx, id, run.session, setup)
	try := run.try
	try.State, try.MemoryBytes, try.ServiceBytes, try.FinishedAt = domain.DockerTryPassed, used.Total, used.Services, time.Now().UTC()
	if err != nil {
		try.State, try.Error = domain.DockerTryFailed, err.Error()
		var failed *ports.DockerSetupError
		if errors.As(err, &failed) {
			try.Step, try.Error, try.Log = failed.Step, failed.Err.Error(), failed.Log
		}
	}
	if err := s.deps.Store.SaveDockerTry(context.WithoutCancel(ctx), id, try); err != nil {
		s.deps.Log.Error("save the try-out of a Docker setup", "project", id, "error", err)
	}
	s.mu.Lock()
	delete(s.runs, id)
	s.mu.Unlock()
}

// Propose saves a setup that waits for the user's approval.
func (s *Service) Propose(ctx context.Context, id domain.ProjectID, by domain.SessionID, data []byte) (Status, error) {
	setup, err := parse(data)
	if err != nil {
		return Status{}, err
	}
	if _, err := s.project(ctx, id); err != nil {
		return Status{}, err
	}
	if err := s.deps.Store.ProposeDockerSetup(ctx, id, setup, by, time.Now().UTC()); err != nil {
		return Status{}, err
	}
	return s.Get(ctx, id)
}

// Approve makes the proposed setup the one that new containers run. The digest
// is the proposal the user read.
func (s *Service) Approve(ctx context.Context, id domain.ProjectID, digest string) (Status, error) {
	return s.answer(ctx, id, digest, func(setup domain.DockerSetup) (bool, error) {
		return s.deps.Store.ApproveDockerSetup(ctx, id, setup, time.Now().UTC())
	})
}

// Decline drops the proposed setup.
func (s *Service) Decline(ctx context.Context, id domain.ProjectID, digest string) (Status, error) {
	return s.answer(ctx, id, digest, func(setup domain.DockerSetup) (bool, error) {
		return s.deps.Store.DeclineDockerSetup(ctx, id, setup)
	})
}

func (s *Service) answer(ctx context.Context, id domain.ProjectID, digest string, save func(domain.DockerSetup) (bool, error)) (Status, error) {
	if _, err := s.project(ctx, id); err != nil {
		return Status{}, err
	}
	record, err := s.deps.Store.GetDockerSetup(ctx, id)
	if err != nil {
		return Status{}, err
	}
	if record.Proposed == nil {
		return Status{}, apierr.NotFound("DOCKER_SETUP_NOT_PROPOSED", "No Docker setup of this project waits for approval")
	}
	saved := false
	if record.Proposed.Digest() == digest {
		if saved, err = save(*record.Proposed); err != nil {
			return Status{}, err
		}
	}
	if !saved {
		return Status{}, apierr.Conflict("DOCKER_SETUP_CHANGED", "The proposed setup has changed since you read it. Read it again", nil)
	}
	return s.Get(ctx, id)
}

// Write starts an agent that writes the project's setup, or changes it as asked.
func (s *Service) Write(ctx context.Context, id domain.ProjectID, harness domain.AgentHarness, change string) (domain.Session, error) {
	project, err := s.project(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	record, err := s.deps.Store.GetDockerSetup(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	session, _, _, err := s.deps.Sessions.Spawn(ctx, ports.SpawnConfig{
		ProjectID: id, Kind: domain.KindWorker, Harness: harness, Docker: true, DockerNoSetup: true, Async: true,
		RequestedMode: domain.SessionModeChat, DisplayName: "Write the Docker setup", DisplayNameExplicit: true,
		Prompt: writePrompt(project, record.Approved != nil, record.Proposed != nil && strings.TrimSpace(change) != "", change),
	})
	return session, err
}

func writePrompt(project domain.ProjectRecord, approved, proposed bool, change string) string {
	var out strings.Builder
	out.WriteString("Write this project's Docker setup, so that every worker can run its app and tests in a container of its own.\n\n")
	out.WriteString("Read `commands/docker.md` of the ao guides first: it has the format and an example. Then:\n\n")
	switch {
	case proposed:
		out.WriteString("1. Start from the setup that waits for the user, `proposed` in `ao docker setup show --json`: they read it and want a change.\n")
	case approved:
		out.WriteString("1. Start from the approved setup: `ao docker setup show --json`.\n")
	default:
		out.WriteString("1. Read how the project is installed, started and tested: its README, package files, CI and any Docker or Compose files. If it has those, reuse their services, versions and variables.\n")
	}
	out.WriteString("2. Write the setup to `/tmp/docker-setup.json`, outside the repository. Include small sample data: enough to sign in and use the main screens. Use the project's own seed command when it has one.\n")
	out.WriteString("3. Run `ao docker setup try /tmp/docker-setup.json`. It builds and runs everything in a throwaway copy of the default branch. Fix what fails and try again until it passes. Never make it pass by leaving out the app, its data or tests that work elsewhere. For `test`, use the project's own tests. If you add a check of your own, check only that a page or an API answers, never its words or looks, because every feature changes those. Say what each part is in `about`, in words that someone who writes no code understands.\n")
	out.WriteString("4. Run `ao docker setup propose /tmp/docker-setup.json`, then tell the user in at most four short, plain sentences. Start with what you need from them: to read and approve it under [How to run your workspace](ao://projects/" + project.ID + "/settings/docker). Only the user can. Then say what it starts and which sample data it loads, and that it worked when you tried it. Leave out commands, file names and technical details unless they ask.\n\n")
	out.WriteString("Do not change, commit or push project files. If the app cannot run in a container without a change to the project, say which one and stop.")
	if project.Kind.WithDefault() == domain.ProjectKindWorkspace {
		out.WriteString("\n\nThis project has several repositories in one folder. Write one setup for all of them: commands start in the main folder, so use `cd <repo> && ...`. Start each app that people use, such as the web app and its API, with one shared set of services.")
	}
	if len(project.Config.PostCreate) > 0 {
		out.WriteString("\n\nThese commands from the project's settings already run in every worker after `prepare`, so do not repeat them:\n")
		for _, command := range project.Config.PostCreate {
			fmt.Fprintf(&out, "- `%s`\n", command)
		}
	}
	if change = strings.TrimSpace(change); change != "" {
		out.WriteString("\n\nThe user asks for this change:\n\n" + change)
	}
	return out.String()
}

// StartServices starts the services of a worker's container and loads its sample
// data, or fresh data on a reset.
func (s *Service) StartServices(ctx context.Context, id domain.SessionID, reset bool) (ports.ContainerApps, error) {
	if box.DockerReview(string(id)) {
		started, err := s.deps.Runner.StartDockerReview(ctx, id)
		if err == nil && started.State == ports.ContainerAppFailed {
			err = &ports.DockerSetupError{Step: started.Step, Log: started.Log, Err: errors.New(started.Error)}
		}
		return started, startError(err)
	}
	session, err := s.deps.Sessions.Get(ctx, id)
	if err != nil {
		return ports.ContainerApps{}, err
	}
	root := box.DockerRoot(session.Metadata.WorkspacePath)
	if root == "" || session.IsTerminated {
		return ports.ContainerApps{}, apierr.Conflict("DOCKER_NOT_USED", "This session does not run in a container", nil)
	}
	started, err := s.deps.Engine.StartServices(ctx, root, reset)
	return started, startError(err)
}

func startError(err error) error {
	switch {
	case errors.Is(err, ports.ErrDockerNoSetup):
		return apierr.Conflict("DOCKER_NO_SETUP", err.Error(), nil)
	case errors.Is(err, ports.ErrDockerSetupLater):
		return apierr.Conflict("DOCKER_SETUP_LATER", err.Error(), nil)
	case errors.Is(err, ports.ErrDockerSetupFailed):
		return apierr.Conflict("DOCKER_SETUP_FAILED", err.Error(), nil)
	}
	return dockerError(err)
}

func dockerError(err error) error {
	switch {
	case errors.Is(err, sessionmanager.ErrNoDockerStart):
		return apierr.Conflict("DOCKER_NOT_WAITING", sessionmanager.ErrNoDockerStart.Error(), nil)
	case errors.Is(err, sessionmanager.ErrNotFound):
		return apierr.NotFound("SESSION_NOT_FOUND", "Unknown session")
	case errors.Is(err, ports.ErrDockerUnsupported):
		return apierr.Conflict("DOCKER_UNSUPPORTED", ports.ErrDockerUnsupported.Error(), nil)
	case errors.Is(err, ports.ErrDockerNotInstalled):
		return apierr.Conflict("DOCKER_NOT_INSTALLED", ports.ErrDockerNotInstalled.Error(), map[string]any{"installUrl": ports.DockerInstallURL})
	case errors.Is(err, ports.ErrDockerDiskFull):
		return apierr.Conflict("DOCKER_DISK_FULL", ports.ErrDockerDiskFull.Error(), nil)
	case errors.Is(err, ports.ErrDockerUnavailable):
		return apierr.Conflict("DOCKER_UNAVAILABLE", ports.ErrDockerUnavailable.Error(), nil)
	}
	return err
}
