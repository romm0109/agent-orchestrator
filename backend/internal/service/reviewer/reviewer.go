// Package reviewer manages custom reviewers: the saved profiles, and which of
// them each project uses.
package reviewer

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/autoreview"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	maxNameLength       = 80
	maxTimeLimitMinutes = 24 * 60
)

// Store is the persistence the service needs.
type Store interface {
	InsertReviewerProfile(ctx context.Context, p domain.ReviewerProfile) error
	UpdateReviewerProfile(ctx context.Context, p domain.ReviewerProfile) (bool, error)
	DeleteReviewerProfile(ctx context.Context, id string) (bool, error)
	GetReviewerProfile(ctx context.Context, id string) (domain.ReviewerProfile, bool, error)
	ListReviewerProfiles(ctx context.Context) ([]domain.ReviewerProfile, error)
	ListProjectReviewers(ctx context.Context, id domain.ProjectID) (map[string]domain.ReviewerMode, error)
	SetProjectReviewer(ctx context.Context, id domain.ProjectID, profileID string, mode domain.ReviewerMode) error
	DeleteProjectReviewer(ctx context.Context, id domain.ProjectID, profileID string) error
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
	InsertReviewerProposal(ctx context.Context, p domain.ReviewerProposal) error
	GetReviewerProposal(ctx context.Context, id string) (domain.ReviewerProposal, bool, error)
	ListPendingReviewerProposals(ctx context.Context) ([]domain.ReviewerProposal, error)
	AnswerReviewerProposal(ctx context.Context, id string, from, to domain.ReviewerProposalState, reviewerID string, at time.Time) (bool, error)
}

// Settings are the parts of a custom reviewer a person edits.
type Settings struct {
	Name             string
	Instructions     string
	Harness          domain.ReviewerHarness
	Model            string
	Effort           string
	Capabilities     domain.ReviewerCapabilities
	TimeLimitMinutes int
}

// ProjectReviewer is a custom reviewer as one project sees it.
type ProjectReviewer struct {
	Profile domain.ReviewerProfile
	Enabled bool
	Mode    domain.ReviewerMode
}

// BuiltIn is the project's built-in reviewer, resolved from its config.
type BuiltIn struct {
	Harness domain.ReviewerHarness
	Model   string
	Effort  string
	Mode    domain.ReviewerMode
}

// Service manages custom reviewers.
type Service struct {
	store   Store
	support func(domain.ReviewerHarness) ports.ReviewerCapabilitySupport
	clock   func() time.Time
}

// New returns a Service backed by store. support reports which permissions an
// agent can enforce.
func New(store Store, support func(domain.ReviewerHarness) ports.ReviewerCapabilitySupport) *Service {
	return &Service{store: store, support: support, clock: func() time.Time { return time.Now().UTC() }}
}

// List returns every custom reviewer, global and per project.
func (s *Service) List(ctx context.Context) ([]domain.ReviewerProfile, error) {
	return s.store.ListReviewerProfiles(ctx)
}

// Create saves a new custom reviewer. An empty projectID makes it global; mode
// says when a project's own reviewer runs and is on demand when empty.
func (s *Service) Create(ctx context.Context, projectID domain.ProjectID, mode domain.ReviewerMode, settings Settings) (domain.ReviewerProfile, error) {
	profile, mode, err := s.draft(ctx, projectID, mode, settings)
	if err != nil {
		return domain.ReviewerProfile{}, err
	}
	return s.insert(ctx, profile, mode)
}

func (s *Service) draft(ctx context.Context, projectID domain.ProjectID, mode domain.ReviewerMode, settings Settings) (domain.ReviewerProfile, domain.ReviewerMode, error) {
	if projectID != "" {
		if _, err := s.project(ctx, projectID); err != nil {
			return domain.ReviewerProfile{}, "", err
		}
	} else if mode != "" {
		return domain.ReviewerProfile{}, "", apierr.Invalid("REVIEWER_MODE_INVALID", "A global reviewer runs when each project says so; leave out mode", nil)
	}
	mode, err := reviewerMode(mode)
	if err != nil {
		return domain.ReviewerProfile{}, "", err
	}
	profile := domain.ReviewerProfile{ID: uuid.NewString(), ProjectID: projectID, CreatedAt: s.clock()}
	if err := s.apply(&profile, settings); err != nil {
		return domain.ReviewerProfile{}, "", err
	}
	return profile, mode, nil
}

func (s *Service) insert(ctx context.Context, profile domain.ReviewerProfile, mode domain.ReviewerMode) (domain.ReviewerProfile, error) {
	if err := s.store.InsertReviewerProfile(ctx, profile); err != nil {
		return domain.ReviewerProfile{}, nameError(err, profile.Name)
	}
	if profile.ProjectID != "" && mode != domain.ReviewerModeOnDemand {
		if err := s.store.SetProjectReviewer(ctx, profile.ProjectID, profile.ID, mode); err != nil {
			return domain.ReviewerProfile{}, err
		}
		if err := s.reviewRunningWorkers(ctx, profile.ProjectID, mode); err != nil {
			return domain.ReviewerProfile{}, err
		}
	}
	return profile, nil
}

// Update replaces a custom reviewer's settings. A review already running
// finishes with the settings it started with.
func (s *Service) Update(ctx context.Context, id string, settings Settings) (domain.ReviewerProfile, error) {
	profile, err := s.profile(ctx, id)
	if err != nil {
		return domain.ReviewerProfile{}, err
	}
	if err := s.apply(&profile, settings); err != nil {
		return domain.ReviewerProfile{}, err
	}
	updated, err := s.store.UpdateReviewerProfile(ctx, profile)
	if err != nil {
		return domain.ReviewerProfile{}, nameError(err, profile.Name)
	}
	if !updated {
		return domain.ReviewerProfile{}, notFound(id)
	}
	return profile, nil
}

// Delete removes a custom reviewer. Its past reviews keep its name.
func (s *Service) Delete(ctx context.Context, id string) error {
	deleted, err := s.store.DeleteReviewerProfile(ctx, id)
	if err != nil {
		return err
	}
	if !deleted {
		return notFound(id)
	}
	return nil
}

// ListForProject returns the project's built-in reviewer, then every custom
// reviewer the project owns or can turn on.
func (s *Service) ListForProject(ctx context.Context, id domain.ProjectID) (BuiltIn, []ProjectReviewer, error) {
	project, err := s.project(ctx, id)
	if err != nil {
		return BuiltIn{}, nil, err
	}
	profiles, err := s.store.ListReviewerProfiles(ctx)
	if err != nil {
		return BuiltIn{}, nil, err
	}
	modes, err := s.store.ListProjectReviewers(ctx, id)
	if err != nil {
		return BuiltIn{}, nil, err
	}
	reviewers := make([]ProjectReviewer, 0, len(profiles))
	for _, profile := range profiles {
		if profile.ProjectID == "" || profile.ProjectID == id {
			reviewers = append(reviewers, projectReviewer(profile, modes))
		}
	}
	return builtIn(project.Config), reviewers, nil
}

// SetForProject turns a global reviewer on or off in a project and sets when a
// reviewer runs there. A project's own reviewers are always on.
func (s *Service) SetForProject(ctx context.Context, projectID domain.ProjectID, id string, enabled bool, mode domain.ReviewerMode) (ProjectReviewer, error) {
	if _, err := s.project(ctx, projectID); err != nil {
		return ProjectReviewer{}, err
	}
	profile, err := s.profile(ctx, id)
	if err != nil {
		return ProjectReviewer{}, err
	}
	if profile.ProjectID != "" && profile.ProjectID != projectID {
		return ProjectReviewer{}, notFound(id)
	}
	if !enabled {
		if profile.ProjectID != "" {
			return ProjectReviewer{}, apierr.Conflict("REVIEWER_ALWAYS_ENABLED", "This reviewer belongs to the project, so it is always on. Delete it to remove it.", nil)
		}
		if err := s.store.DeleteProjectReviewer(ctx, projectID, id); err != nil {
			return ProjectReviewer{}, err
		}
		return projectReviewer(profile, nil), nil
	}
	mode, err = reviewerMode(mode)
	if err != nil {
		return ProjectReviewer{}, err
	}
	if err := s.store.SetProjectReviewer(ctx, projectID, id, mode); err != nil {
		return ProjectReviewer{}, err
	}
	if err := s.reviewRunningWorkers(ctx, projectID, mode); err != nil {
		return ProjectReviewer{}, err
	}
	return projectReviewer(profile, map[string]domain.ReviewerMode{id: mode}), nil
}

func (s *Service) reviewRunningWorkers(ctx context.Context, projectID domain.ProjectID, mode domain.ReviewerMode) error {
	if mode != domain.ReviewerModeAutomatic {
		return nil
	}
	return autoreview.EnableForRunningWorkers(ctx, s.store, projectID, time.Now().UTC())
}

func reviewerMode(mode domain.ReviewerMode) (domain.ReviewerMode, error) {
	switch mode {
	case "", domain.ReviewerModeOnDemand:
		return domain.ReviewerModeOnDemand, nil
	case domain.ReviewerModeAutomatic:
		return mode, nil
	default:
		return "", apierr.Invalid("REVIEWER_MODE_INVALID", "mode must be on_demand or automatic", nil)
	}
}

// Resolve finds a reviewer the project uses by id or name. The project's own
// reviewer wins over a global one with the same name.
func (s *Service) Resolve(ctx context.Context, projectID domain.ProjectID, ref string) (domain.ReviewerProfile, bool, error) {
	_, reviewers, err := s.ListForProject(ctx, projectID)
	if err != nil {
		return domain.ReviewerProfile{}, false, err
	}
	var named domain.ReviewerProfile
	found := false
	for _, reviewer := range reviewers {
		if !reviewer.Enabled {
			continue
		}
		if reviewer.Profile.ID == ref {
			return reviewer.Profile, true, nil
		}
		if strings.EqualFold(reviewer.Profile.Name, ref) && (!found || reviewer.Profile.ProjectID != "") {
			named, found = reviewer.Profile, true
		}
	}
	return named, found, nil
}

// Automatic lists the project's reviewers that run by themselves, the oldest
// first.
func (s *Service) Automatic(ctx context.Context, projectID domain.ProjectID) ([]domain.ReviewerProfile, error) {
	_, reviewers, err := s.ListForProject(ctx, projectID)
	if err != nil {
		return nil, err
	}
	var automatic []domain.ReviewerProfile
	for _, reviewer := range reviewers {
		if reviewer.Enabled && reviewer.Mode == domain.ReviewerModeAutomatic {
			automatic = append(automatic, reviewer.Profile)
		}
	}
	slices.SortStableFunc(automatic, func(a, b domain.ReviewerProfile) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return automatic, nil
}

func (s *Service) apply(profile *domain.ReviewerProfile, settings Settings) error {
	name := strings.TrimSpace(settings.Name)
	if name == "" || len(name) > maxNameLength || domain.SanitizeControlChars(name) != name || strings.ContainsAny(name, "\r\n\t") {
		return apierr.Invalid("REVIEWER_NAME_INVALID", fmt.Sprintf("Name must be one line of 1 to %d characters", maxNameLength), nil)
	}
	instructions := strings.TrimSpace(settings.Instructions)
	if len(instructions) > domain.MaxProjectRulesBytes {
		return apierr.Invalid("REVIEWER_INSTRUCTIONS_TOO_LONG", fmt.Sprintf("Instructions must be at most %d bytes", domain.MaxProjectRulesBytes), nil)
	}
	if !settings.Harness.IsKnown() {
		return apierr.Invalid("REVIEWER_AGENT_UNKNOWN", fmt.Sprintf("Unknown reviewer agent %q", settings.Harness), nil)
	}
	config := domain.AgentConfig{Model: strings.TrimSpace(settings.Model), Effort: strings.TrimSpace(settings.Effort)}
	if err := config.Validate(); err != nil {
		return apierr.Invalid("REVIEWER_AGENT_CONFIG_INVALID", err.Error(), nil)
	}
	if err := settings.Capabilities.Validate(); err != nil {
		return apierr.Invalid("REVIEWER_CAPABILITY_INVALID", err.Error(), nil)
	}
	if err := s.support(settings.Harness).Check(settings.Capabilities); err != nil {
		return apierr.Conflict("REVIEWER_CAPABILITY_UNAVAILABLE", fmt.Sprintf("%s can't be given these permissions: %s", settings.Harness, err), nil)
	}
	limit := settings.TimeLimitMinutes
	if limit == 0 {
		limit = domain.DefaultReviewTimeLimitMinutes
	}
	if limit < 1 || limit > maxTimeLimitMinutes {
		return apierr.Invalid("REVIEWER_TIME_LIMIT_INVALID", fmt.Sprintf("Time limit must be between 1 and %d minutes", maxTimeLimitMinutes), nil)
	}
	profile.Name = name
	profile.Instructions = instructions
	profile.Harness = settings.Harness
	profile.AgentConfig = config
	profile.Capabilities = settings.Capabilities
	profile.TimeLimitMinutes = limit
	profile.UpdatedAt = s.clock()
	return nil
}

func (s *Service) project(ctx context.Context, id domain.ProjectID) (domain.ProjectRecord, error) {
	project, ok, err := s.store.GetProject(ctx, string(id))
	if err != nil {
		return domain.ProjectRecord{}, err
	}
	if !ok || !project.ArchivedAt.IsZero() {
		return domain.ProjectRecord{}, apierr.NotFound("PROJECT_NOT_FOUND", "Unknown project")
	}
	return project, nil
}

func (s *Service) profile(ctx context.Context, id string) (domain.ReviewerProfile, error) {
	profile, ok, err := s.store.GetReviewerProfile(ctx, id)
	if err != nil {
		return domain.ReviewerProfile{}, err
	}
	if !ok {
		return domain.ReviewerProfile{}, notFound(id)
	}
	return profile, nil
}

func projectReviewer(profile domain.ReviewerProfile, modes map[string]domain.ReviewerMode) ProjectReviewer {
	mode, saved := modes[profile.ID]
	if !saved {
		mode = domain.ReviewerModeOnDemand
	}
	return ProjectReviewer{Profile: profile, Enabled: saved || profile.ProjectID != "", Mode: mode}
}

func builtIn(config domain.ProjectConfig) BuiltIn {
	harness, agent := config.DefaultWorkerReviewer()
	if len(config.Reviewers) > 0 {
		harness, agent = config.Reviewers[0].Harness, config.Reviewers[0].AgentConfig
	}
	if harness == "" {
		harness = config.ResolveReviewerHarness(config.Worker.Harness)
	}
	mode := domain.ReviewerModeOnDemand
	if config.AutoReview {
		mode = domain.ReviewerModeAutomatic
	}
	return BuiltIn{Harness: harness, Model: agent.Model, Effort: agent.Effort, Mode: mode}
}

func notFound(id string) error {
	return apierr.NotFound("REVIEWER_NOT_FOUND", fmt.Sprintf("Unknown reviewer %q", id))
}

func nameError(err error, name string) error {
	if errors.Is(err, domain.ErrDuplicateReviewerName) {
		return apierr.Conflict("REVIEWER_NAME_TAKEN", fmt.Sprintf("A reviewer named %q already exists here", name), nil)
	}
	return err
}
