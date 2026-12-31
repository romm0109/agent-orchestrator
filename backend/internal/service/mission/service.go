// Package mission keeps the work a user planned, and the work an orchestrator suggested to them.
package mission

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/caller"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	sessionsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/session"
	"github.com/aoagents/agent-orchestrator/backend/pkg/contract"
)

const (
	maxTitle       = 200
	maxReason      = 1000
	maxDetails     = 64 << 10
	maxSessionName = 100
	// openingPrompt is how long an idle new worker may still be waiting for its first prompt.
	openingPrompt = time.Minute
)

// WorkerState is what a mission's worker does now.
type WorkerState string

const (
	// WorkerWorking has more to do.
	WorkerWorking WorkerState = "working"
	// WorkerNeedsYou waits for the user.
	WorkerNeedsYou WorkerState = "needs_you"
	// WorkerReady finished its part.
	WorkerReady WorkerState = "ready"
	// WorkerMerged has all its pull requests merged.
	WorkerMerged WorkerState = "merged"
	// WorkerEnded was closed without merging anything.
	WorkerEnded WorkerState = "ended"
)

// Progress is how far a mission's workers are together.
type Progress string

const (
	// ProgressWorking has a worker with more to do.
	ProgressWorking Progress = "working"
	// ProgressNeedsYou has a worker that waits for the user.
	ProgressNeedsYou Progress = "needs_you"
	// ProgressReady has only finished workers.
	ProgressReady Progress = "ready"
	// ProgressStopped has no worker left.
	ProgressStopped Progress = "stopped"
)

// Worker is a session that works on a mission.
type Worker struct {
	SessionID domain.SessionID
	Title     string
	Status    domain.DisplayStatus
	State     WorkerState
}

// View is a mission with what its workers do now. Progress is empty unless agents have it in progress.
type View struct {
	domain.Mission
	Workers  []Worker
	Progress Progress
}

// New is a mission to add.
type New struct {
	Title    string
	Details  string
	Assignee domain.MissionAssignee
	Reason   string
}

// Change is what to change about a mission. Nil keeps a value.
type Change struct {
	Title    *string
	Details  *string
	Assignee *domain.MissionAssignee
	State    *domain.MissionState
	// Before moves the mission above that one in its column; empty moves it to the end.
	Before *string
}

type store interface {
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ListMissions(ctx context.Context, project domain.ProjectID) ([]domain.Mission, error)
	AddMission(ctx context.Context, m domain.Mission) error
	UpdateMission(ctx context.Context, m domain.Mission) error
	OrderMissions(ctx context.Context, ids []string) error
	FinishMission(ctx context.Context, id string, at time.Time) error
	AddMissionWorker(ctx context.Context, id string, session domain.SessionID, at time.Time) error
}

type sessions interface {
	List(ctx context.Context, filter sessionsvc.ListFilter) ([]domain.Session, error)
	Get(ctx context.Context, id domain.SessionID) (domain.Session, error)
	Spawn(ctx context.Context, cfg ports.SpawnConfig) (domain.Session, int, int, error)
}

// Service keeps missions and starts their workers.
type Service struct {
	store    store
	sessions sessions
	now      func() time.Time
	// changing lets one request at a time change missions, so a mission can't start twice.
	changing sync.Mutex
}

// NewService returns the mission service.
func NewService(store store, sessions sessions) *Service {
	return &Service{store: store, sessions: sessions, now: func() time.Time { return time.Now().UTC() }}
}

// List returns the missions on a project's board, or also the dismissed ones.
func (s *Service) List(ctx context.Context, project domain.ProjectID, dismissed bool) ([]View, error) {
	if err := s.checkProject(ctx, project); err != nil {
		return nil, err
	}
	missions, err := s.store.ListMissions(ctx, project)
	if err != nil {
		return nil, err
	}
	if !dismissed {
		missions = slices.DeleteFunc(missions, func(m domain.Mission) bool { return m.State == domain.MissionDismissed })
	}
	return s.views(ctx, project, missions)
}

// Add saves a mission. One from an orchestrator waits for the user's OK.
func (s *Service) Add(ctx context.Context, project domain.ProjectID, in New) (View, error) {
	if err := s.checkProject(ctx, project); err != nil {
		return View{}, err
	}
	now := s.now()
	m := domain.Mission{
		ID: uuid.NewString(), ProjectID: project, Title: strings.TrimSpace(in.Title), Details: strings.TrimSpace(in.Details), Assignee: in.Assignee,
		CreatedBy: domain.MissionByUser, State: domain.MissionTodo, CreatedAt: now, UpdatedAt: now,
	}
	if m.Assignee == "" {
		m.Assignee = domain.MissionForAgents
	}
	if caller.From(ctx) != "" {
		if err := s.checkOrchestrator(ctx, project); err != nil {
			return View{}, err
		}
		m.CreatedBy, m.State, m.Reason = domain.MissionByOrchestrator, domain.MissionSuggested, strings.TrimSpace(in.Reason)
	}
	if err := check(m); err != nil {
		return View{}, err
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	missions, err := s.store.ListMissions(ctx, project)
	if err != nil {
		return View{}, err
	}
	m.Position = above(missions)
	if err := s.store.AddMission(ctx, m); err != nil {
		return View{}, err
	}
	return s.view(ctx, m)
}

// Update changes a mission's text or moves it. Only the user can.
func (s *Service) Update(ctx context.Context, project domain.ProjectID, id string, change Change) (View, error) {
	if err := userOnly(ctx); err != nil {
		return View{}, err
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	m, missions, err := s.find(ctx, project, id)
	if err != nil {
		return View{}, err
	}
	if change.Title != nil {
		m.Title = strings.TrimSpace(*change.Title)
	}
	if change.Details != nil {
		m.Details = strings.TrimSpace(*change.Details)
	}
	if change.Assignee != nil && *change.Assignee != m.Assignee {
		if m.State == domain.MissionInProgress {
			return View{}, apierr.Conflict("MISSION_IN_PROGRESS", "This mission has already started, so who does it can't change", nil)
		}
		m.Assignee = *change.Assignee
	}
	if change.State != nil && *change.State != m.State {
		m.State, m.DoneAt, m.Position = *change.State, time.Time{}, above(missions)
		if m.State == domain.MissionDone {
			m.DoneAt = s.now()
		}
		if m.State == domain.MissionInProgress && m.Assignee == domain.MissionForAgents && len(m.Workers) == 0 {
			return View{}, apierr.Conflict("MISSION_NEEDS_START", "Start this mission so that a worker takes it", nil)
		}
	}
	if err := check(m); err != nil {
		return View{}, err
	}
	m.UpdatedAt = s.now()
	if err := s.store.UpdateMission(ctx, m); err != nil {
		return View{}, err
	}
	if change.Before != nil {
		if err := s.store.OrderMissions(ctx, orderBefore(missions, m, *change.Before)); err != nil {
			return View{}, err
		}
	}
	return s.view(ctx, m)
}

// Start gives a mission to a new worker. Only the user can.
func (s *Service) Start(ctx context.Context, project domain.ProjectID, id string) (View, error) {
	if err := userOnly(ctx); err != nil {
		return View{}, err
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	m, missions, err := s.find(ctx, project, id)
	if err != nil {
		return View{}, err
	}
	if m.Assignee != domain.MissionForAgents {
		return View{}, apierr.Conflict("MISSION_FOR_USER", "This mission is for you, so no worker can start it", nil)
	}
	switch m.State {
	case domain.MissionSuggested, domain.MissionTodo:
	case domain.MissionInProgress:
		now, err := s.view(ctx, m)
		if err != nil {
			return View{}, err
		}
		if now.Progress != ProgressStopped {
			return View{}, apierr.Conflict("MISSION_ALREADY_STARTED", "A worker is already on this mission", nil)
		}
	default:
		return View{}, apierr.Conflict("MISSION_NOT_OPEN", "Move this mission to To do before you start it", nil)
	}
	prompt := m.Title
	if m.Details != "" {
		prompt += "\n\n" + m.Details
	}
	session, _, _, err := s.sessions.Spawn(ctx, ports.SpawnConfig{
		ProjectID: project, Kind: domain.KindWorker, Prompt: prompt, DisplayName: shorten(m.Title, maxSessionName), DisplayNameExplicit: true, Async: true,
	})
	if err != nil {
		return View{}, err
	}
	ctx = context.WithoutCancel(ctx)
	if err := s.store.AddMissionWorker(ctx, m.ID, session.ID, s.now()); err != nil {
		return View{}, err
	}
	m.Workers = append(m.Workers, session.ID)
	if m.State != domain.MissionInProgress {
		m.State, m.Position = domain.MissionInProgress, above(missions)
	}
	m.UpdatedAt = s.now()
	if err := s.store.UpdateMission(ctx, m); err != nil {
		return View{}, err
	}
	return s.view(ctx, m)
}

// AddWorker links another worker to a mission the user already started.
func (s *Service) AddWorker(ctx context.Context, project domain.ProjectID, id string, session domain.SessionID) (View, error) {
	if caller.From(ctx) != "" {
		if err := s.checkOrchestrator(ctx, project); err != nil {
			return View{}, err
		}
	}
	s.changing.Lock()
	defer s.changing.Unlock()
	m, _, err := s.find(ctx, project, id)
	if err != nil {
		return View{}, err
	}
	if m.State != domain.MissionInProgress || m.Assignee != domain.MissionForAgents {
		return View{}, apierr.Conflict("MISSION_NOT_STARTED", "Only the user starts a mission. A worker can join once it is in progress", nil)
	}
	worker, err := s.sessions.Get(ctx, session)
	if err != nil {
		return View{}, err
	}
	if worker.ProjectID != project || worker.Kind != domain.KindWorker {
		return View{}, apierr.Invalid("MISSION_WORKER_INVALID", "The session must be a worker of the same project", nil)
	}
	if err := s.store.AddMissionWorker(ctx, m.ID, worker.ID, s.now()); err != nil {
		return View{}, err
	}
	if !slices.Contains(m.Workers, worker.ID) {
		m.Workers = append(m.Workers, worker.ID)
	}
	return s.view(ctx, m)
}

func userOnly(ctx context.Context) error {
	if caller.From(ctx) != "" {
		return apierr.Forbidden("MISSION_USER_ONLY", "Only the user adds, starts, changes and finishes missions, on the Missions board in the app")
	}
	return nil
}

func (s *Service) checkOrchestrator(ctx context.Context, project domain.ProjectID) error {
	session, err := s.sessions.Get(ctx, domain.SessionID(caller.From(ctx)))
	if err != nil {
		return err
	}
	if session.Kind != domain.KindOrchestrator || session.ProjectID != project {
		return apierr.Forbidden("MISSION_ORCHESTRATOR_ONLY", "Only the project's own orchestrator can do this")
	}
	return nil
}

func (s *Service) checkProject(ctx context.Context, id domain.ProjectID) error {
	_, ok, err := s.store.GetProject(ctx, string(id))
	if err == nil && !ok {
		return apierr.NotFound("PROJECT_NOT_FOUND", "Unknown project")
	}
	return err
}

func (s *Service) find(ctx context.Context, project domain.ProjectID, id string) (domain.Mission, []domain.Mission, error) {
	missions, err := s.store.ListMissions(ctx, project)
	if err != nil {
		return domain.Mission{}, nil, err
	}
	for _, m := range missions {
		if m.ID == id {
			return m, missions, nil
		}
	}
	return domain.Mission{}, nil, apierr.NotFound("MISSION_NOT_FOUND", "This mission is no longer in the project")
}

func (s *Service) view(ctx context.Context, m domain.Mission) (View, error) {
	views, err := s.views(ctx, m.ProjectID, []domain.Mission{m})
	if err != nil {
		return View{}, err
	}
	return views[0], nil
}

func (s *Service) views(ctx context.Context, project domain.ProjectID, missions []domain.Mission) ([]View, error) {
	byID := map[domain.SessionID]domain.Session{}
	if slices.ContainsFunc(missions, func(m domain.Mission) bool { return len(m.Workers) > 0 }) {
		list, err := s.sessions.List(ctx, sessionsvc.ListFilter{ProjectID: project})
		if err != nil {
			return nil, err
		}
		for _, session := range list {
			byID[session.ID] = session
		}
	}
	now := s.now()
	views := make([]View, 0, len(missions))
	for _, m := range missions {
		view := View{Mission: m, Workers: []Worker{}}
		for _, id := range m.Workers {
			if session, ok := byID[id]; ok {
				view.Workers = append(view.Workers, worker(session, now))
			}
		}
		if m.State == domain.MissionInProgress && m.Assignee == domain.MissionForAgents {
			if merged(view.Workers) {
				if err := s.store.FinishMission(ctx, m.ID, now); err != nil {
					return nil, err
				}
				view.State, view.DoneAt = domain.MissionDone, now
			} else {
				view.Progress = progress(view.Workers)
			}
		}
		views = append(views, view)
	}
	return views, nil
}

func worker(session domain.Session, now time.Time) Worker {
	title := session.DisplayName
	if title == "" {
		title = string(session.ID)
	}
	return Worker{SessionID: session.ID, Title: title, Status: session.DisplayStatus, State: workerState(session, now)}
}

func workerState(session domain.Session, now time.Time) WorkerState {
	open, landed := 0, 0
	for _, pr := range session.PRs {
		switch {
		case pr.Merged:
			landed++
		case !pr.Closed:
			open++
		}
	}
	switch {
	case landed > 0 && open == 0 && (session.IsTerminated || session.KanbanColumn == domain.KanbanReady):
		return WorkerMerged
	case session.IsTerminated, session.ProvisionState == domain.SessionProvisionFailed:
		return WorkerEnded
	case session.DisplayStatus == contract.DisplayNeedsInput, session.DisplayStatus == contract.DisplayBlocked,
		session.DisplayStatus == contract.DisplayExited, session.DisplayStatus == contract.DisplayInterrupted:
		return WorkerNeedsYou
	case session.KanbanColumn == domain.KanbanReady, session.DisplayStatus == contract.DisplayAwaitingReview:
		return WorkerReady
	case session.KanbanColumn == domain.KanbanBuilding && session.DisplayStatus == contract.DisplayIdle && session.WorkerQueue == nil &&
		session.ProvisionState != domain.SessionProvisionProvisioning && now.Sub(session.CreatedAt) > openingPrompt:
		return WorkerReady
	}
	return WorkerWorking
}

func merged(workers []Worker) bool {
	landed := false
	for _, w := range workers {
		switch w.State {
		case WorkerMerged:
			landed = true
		case WorkerEnded:
		default:
			return false
		}
	}
	return landed
}

func progress(workers []Worker) Progress {
	out := ProgressStopped
	for _, w := range workers {
		switch w.State {
		case WorkerNeedsYou:
			return ProgressNeedsYou
		case WorkerWorking:
			out = ProgressWorking
		case WorkerReady, WorkerMerged:
			if out == ProgressStopped {
				out = ProgressReady
			}
		}
	}
	return out
}

func check(m domain.Mission) error {
	switch {
	case m.Title == "":
		return apierr.Invalid("MISSION_TITLE_REQUIRED", "Say what needs to happen", nil)
	case utf8.RuneCountInString(m.Title) > maxTitle:
		return apierr.Invalid("MISSION_TITLE_TOO_LONG", "Keep the title to 200 characters and put the rest in the details", nil)
	case len(m.Details) > maxDetails:
		return apierr.Invalid("MISSION_DETAILS_TOO_LONG", "The details must be 64 KiB or fewer", nil)
	case utf8.RuneCountInString(m.Reason) > maxReason:
		return apierr.Invalid("MISSION_REASON_TOO_LONG", "The reason must be 1000 characters or fewer", nil)
	case !m.Assignee.Valid():
		return apierr.Invalid("MISSION_ASSIGNEE_INVALID", `assignee must be "agents" or "me"`, nil)
	case !m.State.Valid():
		return apierr.Invalid("MISSION_STATE_INVALID", "Unknown mission state", nil)
	}
	return nil
}

func above(missions []domain.Mission) int64 {
	if len(missions) == 0 {
		return 0
	}
	return missions[0].Position - 1
}

func orderBefore(missions []domain.Mission, moved domain.Mission, before string) []string {
	ids := make([]string, 0, len(missions))
	placed := false
	for _, m := range missions {
		if m.ID == moved.ID {
			continue
		}
		if m.ID == before {
			ids = append(ids, moved.ID)
			placed = true
		}
		ids = append(ids, m.ID)
	}
	if !placed {
		ids = append(ids, moved.ID)
	}
	return ids
}

func shorten(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return strings.TrimSpace(string(runes[:limit-1])) + "…"
}
