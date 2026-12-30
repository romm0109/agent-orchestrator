// Package localservice owns the services a user runs on this computer from
// their own clones: how each one starts, what each clone holds, and switching a
// clone to a branch or a worker's task without losing the user's files.
package localservice

import (
	"cmp"
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/localrun"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	lookFor        = 2 * time.Second
	seenFor        = 8 * time.Second
	shutdownLimit  = 15 * time.Second
	problemLines   = 8
	maxNeedFiles   = 20
	maxTaskTargets = 50
	// workerInCloneFor is how long a worker counts as using a clone after it last worked there.
	workerInCloneFor = time.Hour
)

type store interface {
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ListLocalServices(ctx context.Context) ([]domain.LocalService, error)
	AddLocalService(ctx context.Context, service domain.LocalService) error
	UpdateLocalService(ctx context.Context, service domain.LocalService) (bool, error)
	DeleteLocalService(ctx context.Context, id string) error
	GetLocalFolder(ctx context.Context, folder string) (domain.LocalFolderState, error)
	PutLocalFolder(ctx context.Context, folder string, state domain.LocalFolderState) error
	ListSessions(ctx context.Context, project domain.ProjectID) ([]domain.SessionRecord, error)
	ListLiveSessions(ctx context.Context) ([]domain.SessionRecord, error)
	ListSessionLocalClones(ctx context.Context) (map[domain.SessionID][]domain.LocalClone, error)
	ListSessionWorktrees(ctx context.Context, sessionID domain.SessionID) ([]domain.SessionWorktreeRecord, error)
}

// Deps is what the service needs from the daemon.
type Deps struct {
	Store  store
	Notify func(ctx context.Context, intent ports.NotificationIntent) error
	Logger *slog.Logger
}

// Service runs local services.
type Service struct {
	deps   Deps
	ctx    context.Context
	cancel context.CancelFunc
	work   sync.WaitGroup

	// planning lets one request at a time decide what happens to the clones.
	planning sync.Mutex

	mu    sync.Mutex
	runs  map[string]*run
	jobs  map[string]*job
	looks map[string]look
	seen  map[string]seen
	ports portLook
}

type look struct {
	at       time.Time
	checkout localrun.Checkout
	err      error
}

type seen struct {
	at    time.Time
	value string
}

type portLook struct {
	at    time.Time
	ports map[int]int
}

// New returns the service and ends what an earlier daemon left running.
func New(deps Deps) *Service {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{deps: deps, ctx: ctx, cancel: cancel, runs: map[string]*run{}, jobs: map[string]*job{}, looks: map[string]look{}, seen: map[string]seen{}}
	s.planning.Lock()
	s.work.Go(func() {
		defer s.planning.Unlock()
		services, err := deps.Store.ListLocalServices(ctx)
		if err != nil {
			deps.Logger.Warn("list local services", "err", err)
		}
		for _, service := range services {
			localrun.EndLeftovers(ctx, service.ID)
		}
	})
	return s
}

// Close stops every service.
func (s *Service) Close() {
	s.cancel()
	s.mu.Lock()
	running := make([]*run, 0, len(s.runs))
	for _, r := range s.runs {
		running = append(running, r)
	}
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		var stops sync.WaitGroup
		for _, r := range running {
			stops.Go(func() { _ = s.stopRun(r) })
		}
		stops.Wait()
		s.work.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownLimit):
		s.deps.Logger.Warn("local services did not stop in time")
	}
}

func (s *Service) checkProject(ctx context.Context, id domain.ProjectID) error {
	_, ok, err := s.deps.Store.GetProject(ctx, string(id))
	if err != nil {
		return err
	}
	if !ok {
		return apierr.NotFound("PROJECT_NOT_FOUND", "Unknown project")
	}
	return nil
}

func (s *Service) services(ctx context.Context, project domain.ProjectID) ([]domain.LocalService, error) {
	all, err := s.deps.Store.ListLocalServices(ctx)
	for i := range all {
		all[i].ReadyPath = domain.WebPath(all[i].ReadyPath)
	}
	return slices.DeleteFunc(all, func(service domain.LocalService) bool { return service.ProjectID != project }), err
}

func (s *Service) service(ctx context.Context, project domain.ProjectID, id string) (domain.LocalService, error) {
	services, err := s.services(ctx, project)
	if err != nil {
		return domain.LocalService{}, err
	}
	for _, service := range services {
		if service.ID == id {
			return service, nil
		}
	}
	return domain.LocalService{}, apierr.NotFound("LOCAL_SERVICE_NOT_FOUND", "This service is no longer in the project")
}

func (s *Service) checked(ctx context.Context, project domain.ProjectID, id string, cfg domain.LocalServiceConfig) (domain.LocalServiceConfig, error) {
	cfg, err := cfg.Normalized()
	if err != nil {
		return cfg, apierr.Invalid("LOCAL_SERVICE_INVALID", upperFirst(err.Error()), nil)
	}
	if info, err := os.Stat(cfg.Folder); err != nil || !info.IsDir() {
		return cfg, apierr.Invalid("LOCAL_SERVICE_FOLDER", "There is no folder at "+cfg.Folder, nil)
	}
	services, err := s.services(ctx, project)
	if err != nil {
		return cfg, err
	}
	for _, other := range services {
		if other.ID != id && strings.EqualFold(other.Name, cfg.Name) {
			return cfg, apierr.Conflict("LOCAL_SERVICE_NAME_TAKEN", "This project already has a service named "+other.Name, nil)
		}
	}
	return cfg, nil
}

func upperFirst(text string) string {
	if text == "" {
		return text
	}
	return strings.ToUpper(text[:1]) + text[1:]
}

// Add saves a new service. It does not start it.
func (s *Service) Add(ctx context.Context, project domain.ProjectID, cfg domain.LocalServiceConfig) (domain.LocalService, error) {
	if err := s.checkProject(ctx, project); err != nil {
		return domain.LocalService{}, err
	}
	cfg, err := s.checked(ctx, project, "", cfg)
	if err != nil {
		return domain.LocalService{}, err
	}
	service := domain.LocalService{ID: uuid.NewString(), ProjectID: project, LocalServiceConfig: cfg, AskedBy: domain.SessionID(caller.From(ctx)), CreatedAt: time.Now().UTC()}
	return service, s.deps.Store.AddLocalService(ctx, service)
}

// Update replaces how a service runs. A running one keeps its old settings
// until it restarts.
func (s *Service) Update(ctx context.Context, project domain.ProjectID, id string, cfg domain.LocalServiceConfig) (domain.LocalService, error) {
	service, err := s.service(ctx, project, id)
	if err != nil {
		return service, err
	}
	if cfg, err = s.checked(ctx, project, id, cfg); err != nil {
		return service, err
	}
	switch agent := domain.SessionID(caller.From(ctx)); {
	case agent == "":
		service.AskedBy = ""
	case cfg.Commands() != service.Commands():
		service.AskedBy = agent
	}
	service.LocalServiceConfig = cfg
	ok, err := s.deps.Store.UpdateLocalService(ctx, service)
	if err == nil && !ok {
		err = apierr.NotFound("LOCAL_SERVICE_NOT_FOUND", "This service is no longer in the project")
	}
	return service, err
}

// Remove stops a service and forgets it. Its folder stays as it is.
func (s *Service) Remove(ctx context.Context, project domain.ProjectID, id string) error {
	service, err := s.service(ctx, project, id)
	if err != nil {
		return err
	}
	if err := s.stopServices(ctx, []domain.LocalService{service}); err != nil {
		return err
	}
	if err := s.deps.Store.DeleteLocalService(ctx, id); err != nil {
		return err
	}
	s.mu.Lock()
	delete(s.runs, id)
	s.mu.Unlock()
	return nil
}

// Logs returns a service's output after line seq.
func (s *Service) Logs(ctx context.Context, project domain.ProjectID, id string, seq int64) ([]localrun.Line, error) {
	if _, err := s.service(ctx, project, id); err != nil {
		return nil, err
	}
	s.mu.Lock()
	r := s.runs[id]
	s.mu.Unlock()
	if r == nil {
		return nil, nil
	}
	return r.log.After(seq), nil
}

// top is the clone that holds a service, or its folder when that is no clone.
func top(ctx context.Context, service domain.LocalService) (folder string, clone bool) {
	if folder := localrun.Top(ctx, service.Folder); folder != "" {
		return folder, true
	}
	return localrun.Resolved(service.Folder), false
}

func (s *Service) checkout(ctx context.Context, folder string, fresh bool) (localrun.Checkout, error) {
	s.mu.Lock()
	known, ok := s.looks[folder]
	s.mu.Unlock()
	if ok && !fresh && time.Since(known.at) < lookFor {
		return known.checkout, known.err
	}
	checkout, err := localrun.Look(ctx, folder)
	if ctx.Err() == nil {
		s.mu.Lock()
		s.looks[folder] = look{at: time.Now(), checkout: checkout, err: err}
		s.mu.Unlock()
	}
	return checkout, err
}

func (s *Service) listeners(ctx context.Context, fresh bool) map[int]int {
	s.mu.Lock()
	known := s.ports
	s.mu.Unlock()
	if !fresh && known.ports != nil && time.Since(known.at) < lookFor {
		return known.ports
	}
	found, err := localrun.Listeners(ctx)
	if err != nil {
		s.deps.Logger.Warn("read listening ports", "err", err)
		return known.ports
	}
	s.mu.Lock()
	s.ports = portLook{at: time.Now(), ports: found}
	s.mu.Unlock()
	return found
}

// holds says what a clone has checked out. source is nil when the user chose it
// outside the panel; stranded is set when commits were made on top of a task.
func holds(state domain.LocalFolderState, checkout localrun.Checkout) (now domain.LocalSource, source, home *domain.LocalSource, stranded bool) {
	if state.Source != nil {
		attached := checkout.Branch != "" && state.Source.SessionID == "" && checkout.Branch == state.Source.Branch
		if attached || checkout.Branch == "" && checkout.Head == state.Source.Commit {
			return *state.Source, state.Source, state.Home, false
		}
		if checkout.Branch == "" {
			return domain.LocalSource{Commit: checkout.Head}, nil, state.Home, true
		}
	}
	if checkout.Branch != "" {
		return domain.LocalSource{Branch: checkout.Branch, Commit: checkout.Head}, nil, nil, false
	}
	return domain.LocalSource{Commit: checkout.Head}, nil, nil, false
}

// workersIn returns the live workers that work, or worked a moment ago, directly in the clone.
func (s *Service) workersIn(ctx context.Context, folder string) ([]domain.SessionRecord, error) {
	live, err := s.deps.Store.ListLiveSessions(ctx)
	if err != nil {
		return nil, err
	}
	clones, err := s.deps.Store.ListSessionLocalClones(ctx)
	if err != nil {
		return nil, err
	}
	var workers []domain.SessionRecord
	for _, session := range live {
		if session.Kind != domain.KindWorker {
			continue
		}
		places, err := s.places(ctx, session)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(places, func(p place) bool { return p.path != "" && localrun.Holds(ctx, p.path, folder) }) ||
			slices.ContainsFunc(clones[session.ID], func(c domain.LocalClone) bool {
				return time.Since(c.LastUsedAt) < workerInCloneFor && localrun.Holds(ctx, c.Path, folder)
			}) {
			workers = append(workers, session)
		}
	}
	return workers, nil
}

type place struct{ path, repo, branch, base string }

func (s *Service) places(ctx context.Context, session domain.SessionRecord) ([]place, error) {
	worktrees, err := s.deps.Store.ListSessionWorktrees(ctx, session.ID)
	if err != nil {
		return nil, err
	}
	places := make([]place, 0, 1+len(worktrees))
	for _, w := range worktrees {
		places = append(places, place{path: w.WorktreePath, repo: w.RepoPath, branch: w.Branch, base: w.BaseSHA})
	}
	meta := session.Metadata
	return append(places, place{path: meta.WorkspacePath, repo: meta.WorkspaceRepoPath, branch: meta.Branch, base: meta.DiffBaseSHA}), nil
}

// workerFor finds where a worker's code for the clone is.
func (s *Service) workerFor(ctx context.Context, session domain.SessionRecord, folder string) (localrun.Worker, bool, error) {
	places, err := s.places(ctx, session)
	if err != nil {
		return localrun.Worker{}, false, err
	}
	for _, p := range places {
		if p.path == "" || localrun.Holds(ctx, p.path, folder) {
			continue
		}
		worker := localrun.Worker{SessionID: session.ID, Title: title(session), Path: p.path, Branch: p.branch, Base: p.base}
		if _, err := os.Stat(p.path); err != nil {
			worker.Path = ""
		}
		if p.repo != "" && localrun.Resolved(p.repo) == folder ||
			worker.Path != "" && localrun.SameRepository(ctx, worker.Path, folder) ||
			worker.Path == "" && p.repo != "" && localrun.SameRepository(ctx, p.repo, folder) {
			return worker, worker.Path != "" || worker.Branch != "", nil
		}
	}
	return localrun.Worker{}, false, nil
}

func title(session domain.SessionRecord) string {
	return cmp.Or(strings.TrimSpace(session.DisplayName), string(session.ID))
}

func (s *Service) orchestrator(ctx context.Context, project domain.ProjectID) (domain.SessionRecord, bool) {
	sessions, err := s.deps.Store.ListSessions(ctx, project)
	if err != nil {
		return domain.SessionRecord{}, false
	}
	for _, session := range slices.Backward(sessions) {
		if session.Kind == domain.KindOrchestrator && !session.IsTerminated {
			return session, true
		}
	}
	return domain.SessionRecord{}, false
}

// Target is a branch or a worker's task the project's clones can run.
type Target struct {
	Source domain.LocalSource
	// Folders are the clones that have it.
	Folders []string
	At      time.Time
	Live    bool
}

// Targets lists the workers' tasks and the branches the project's services can run.
func (s *Service) Targets(ctx context.Context, project domain.ProjectID) (tasks, branches []Target, err error) {
	services, err := s.services(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	var folders []string
	for _, service := range services {
		if folder, clone := top(ctx, service); clone && !slices.Contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	sessions, err := s.deps.Store.ListSessions(ctx, project)
	if err != nil {
		return nil, nil, err
	}
	slices.SortStableFunc(sessions, func(a, b domain.SessionRecord) int {
		if a.IsTerminated != b.IsTerminated {
			if a.IsTerminated {
				return 1
			}
			return -1
		}
		return b.UpdatedAt.Compare(a.UpdatedAt)
	})
	for _, session := range sessions {
		if session.Kind != domain.KindWorker || len(tasks) == maxTaskTargets {
			continue
		}
		task := Target{Source: domain.LocalSource{SessionID: session.ID, Title: title(session), Branch: session.Metadata.Branch}, At: session.UpdatedAt, Live: !session.IsTerminated}
		for _, folder := range folders {
			worker, ok, err := s.workerFor(ctx, session, folder)
			if err != nil {
				return nil, nil, err
			}
			if ok && (task.Live || worker.Path != "") {
				task.Folders = append(task.Folders, folder)
			}
		}
		if len(task.Folders) > 0 {
			tasks = append(tasks, task)
		}
	}
	byName := map[string]int{}
	for _, folder := range folders {
		found, err := localrun.Branches(ctx, folder)
		if err != nil {
			return nil, nil, errors.Errorf("list branches of %s: %w", folder, err)
		}
		for _, branch := range found {
			i, ok := byName[branch.Name]
			if !ok {
				i = len(branches)
				byName[branch.Name] = i
				branches = append(branches, Target{Source: domain.LocalSource{Branch: branch.Name}})
			}
			branches[i].Folders = append(branches[i].Folders, folder)
			if branch.At.After(branches[i].At) {
				branches[i].At = branch.At
			}
		}
	}
	slices.SortStableFunc(branches, func(a, b Target) int { return b.At.Compare(a.At) })
	return tasks, branches, nil
}
