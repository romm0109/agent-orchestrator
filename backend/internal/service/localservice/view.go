package localservice

import (
	"context"
	"os"
	"slices"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/localrun"
)

// State is what a service does now.
type State string

const (
	// StateStopped means nothing answers and nothing was started.
	StateStopped State = "stopped"
	// StateStarting means its clone switches, or it has not answered yet.
	StateStarting State = "starting"
	// StateRunning means it answers.
	StateRunning State = "running"
	// StateFailed means it did not start, or stopped by itself.
	StateFailed State = "failed"
	// StateNotAnswering means it runs but did not answer in time.
	StateNotAnswering State = "not_answering"
	// StateOutside means something started outside the panel uses its port.
	StateOutside State = "outside"
)

// Outside is what uses a port that the panel did not start.
type Outside struct {
	Port   int
	PID    int
	Folder string
	Source domain.LocalSource
	// Service is set when it is another of the panel's services.
	Service *domain.LocalService
}

// Stoppable reports whether the panel can stop it once the user agrees.
func (o Outside) Stoppable() bool {
	return o.Service != nil || o.PID != 0 && o.PID != os.Getpid()
}

// ServiceStatus is one service with what it does now.
type ServiceStatus struct {
	Service domain.LocalService
	State   State
	// Clone is the folder that holds the code; services in the same one switch together.
	Clone     string
	Problem   *Problem
	Outside   *Outside
	StartedAt time.Time
}

// Switch is a running or failed switch or start in a clone.
type Switch struct {
	From, To  *domain.LocalSource
	Steps     []Step
	Problem   *Problem
	Running   bool
	StartedAt time.Time
	Services  []string
}

// Clone is a folder the services run from, with the code it holds.
type Clone struct {
	Folder string
	// Git is false for a folder that is in no clone; it can't switch.
	Git  bool
	Now  domain.LocalSource
	Home *domain.LocalSource
	// Newer means the worker changed its files after they were copied.
	Newer      bool
	Unfinished int
	PutAside   []domain.LocalPutAside
	Workers    []domain.LocalSource
	Switch     *Switch
	Error      string
}

// Status is everything the panel shows.
type Status struct {
	Services []ServiceStatus
	Clones   []Clone
}

// Get reads what the project's services do now.
func (s *Service) Get(ctx context.Context, project domain.ProjectID) (Status, error) {
	services, err := s.pick(ctx, project, nil)
	if err != nil {
		return Status{}, err
	}
	var status Status
	listeners := s.listeners(ctx, false)
	for _, service := range services {
		folder, isClone := top(ctx, service)
		if !slices.ContainsFunc(status.Clones, func(c Clone) bool { return c.Folder == folder }) {
			clone, err := s.clone(ctx, project, folder, isClone)
			if err != nil {
				return Status{}, err
			}
			status.Clones = append(status.Clones, clone)
		}
		status.Services = append(status.Services, s.status(ctx, service, folder, listeners))
	}
	return status, nil
}

func (s *Service) status(ctx context.Context, service domain.LocalService, folder string, listeners map[int]int) ServiceStatus {
	out := ServiceStatus{Service: service, Clone: folder, State: StateStopped}
	s.mu.Lock()
	j, r := s.jobs[folder], s.runs[service.ID]
	busy := j != nil && !j.done() && slices.Contains(j.services, service.ID)
	alive := r.alive()
	if r != nil && r.problem != nil {
		problem := *r.problem
		out.Problem = &problem
	}
	switch {
	case alive && r.ready:
		out.State, out.StartedAt = StateRunning, r.process.Started
	case alive && out.Problem != nil:
		out.State, out.StartedAt = StateNotAnswering, r.process.Started
	case alive || busy:
		out.State, out.Problem = StateStarting, nil
	case out.Problem != nil:
		out.State = StateFailed
	}
	s.mu.Unlock()
	if pid, taken := listeners[service.Port]; taken && service.Port != 0 && !alive && !busy {
		outside := s.outside(ctx, service.Port, pid)
		out.State, out.Outside = StateOutside, &outside
	}
	return out
}

// outside names what uses a port.
func (s *Service) outside(ctx context.Context, port, pid int) Outside {
	out := Outside{Port: port, PID: pid}
	s.mu.Lock()
	for _, r := range s.runs {
		if r.alive() && r.service.Port == port {
			service := r.service
			out.Service = &service
		}
	}
	s.mu.Unlock()
	if out.Service != nil {
		out.Folder = out.Service.Folder
		return out
	}
	if pid == os.Getpid() {
		return out
	}
	if out.Folder = localrun.FolderOf(ctx, pid); out.Folder == "" {
		return out
	}
	folder := localrun.Top(ctx, out.Folder)
	if folder == "" {
		return out
	}
	if checkout, err := s.checkout(ctx, folder, false); err == nil {
		state, err := s.deps.Store.GetLocalFolder(ctx, folder)
		if err != nil {
			return out
		}
		out.Source, _, _, _ = holds(state, checkout)
	}
	if out.Source.SessionID == "" {
		s.nameWorker(ctx, folder, &out.Source)
	}
	return out
}

func (s *Service) nameWorker(ctx context.Context, folder string, source *domain.LocalSource) {
	live, err := s.deps.Store.ListLiveSessions(ctx)
	if err != nil {
		return
	}
	for _, session := range live {
		if path := session.Metadata.WorkspacePath; session.Kind == domain.KindWorker && path != "" && localrun.Resolved(path) == folder {
			source.SessionID, source.Title = session.ID, title(session)
			return
		}
	}
}

func (s *Service) clone(ctx context.Context, project domain.ProjectID, folder string, git bool) (Clone, error) {
	out := Clone{Folder: folder, Git: git}
	s.mu.Lock()
	if j := s.jobs[folder]; j != nil {
		out.Switch = &Switch{From: j.from, To: j.to, Steps: slices.Clone(j.steps), Running: !j.done(), StartedAt: j.started, Services: j.services}
		if j.done() {
			out.Switch.Problem = j.problem
		}
	}
	s.mu.Unlock()
	if !git {
		return out, nil
	}
	checkout, err := s.checkout(ctx, folder, false)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		out.Error = err.Error()
		return out, nil
	}
	state, err := s.deps.Store.GetLocalFolder(ctx, folder)
	if err != nil {
		return out, err
	}
	var source *domain.LocalSource
	out.Now, source, out.Home, _ = holds(state, checkout)
	out.Unfinished, out.PutAside = len(checkout.Unfinished), state.PutAside
	workers, err := s.workersIn(ctx, folder)
	if err != nil {
		return out, err
	}
	for _, worker := range workers {
		out.Workers = append(out.Workers, domain.LocalSource{SessionID: worker.ID, Title: title(worker)})
	}
	if source != nil && source.SessionID != "" {
		out.Newer, err = s.newer(ctx, project, folder, *source)
	}
	return out, err
}

func (s *Service) newer(ctx context.Context, project domain.ProjectID, folder string, source domain.LocalSource) (bool, error) {
	key := string(source.SessionID) + "\x00" + folder
	s.mu.Lock()
	known, ok := s.seen[key]
	s.mu.Unlock()
	if !ok || time.Since(known.at) > seenFor {
		sessions, err := s.deps.Store.ListSessions(ctx, project)
		if err != nil {
			return false, err
		}
		known = seen{at: time.Now()}
		for _, session := range sessions {
			if session.ID != source.SessionID {
				continue
			}
			worker, ok, err := s.workerFor(ctx, session, folder)
			if err != nil {
				return false, err
			}
			if ok && worker.Path != "" {
				known.value = localrun.Seen(ctx, worker.Path)
			}
		}
		s.mu.Lock()
		s.seen[key] = known
		s.mu.Unlock()
	}
	return known.value != "" && source.Seen != "" && known.value != source.Seen, nil
}
