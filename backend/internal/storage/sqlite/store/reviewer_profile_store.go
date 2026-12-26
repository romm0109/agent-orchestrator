package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// InsertReviewerProfile saves a new custom reviewer.
func (s *Store) InsertReviewerProfile(ctx context.Context, p domain.ReviewerProfile) error {
	capabilities, err := json.Marshal(p.Capabilities)
	if err != nil {
		return errors.Errorf("encode reviewer capabilities: %w", err)
	}
	var projectID *domain.ProjectID
	if p.ProjectID != "" {
		projectID = &p.ProjectID
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	err = s.qw.InsertReviewerProfile(ctx, gen.InsertReviewerProfileParams{
		ID: p.ID, ProjectID: projectID, Name: p.Name, Instructions: p.Instructions, Harness: p.Harness,
		Model: p.AgentConfig.Model, Effort: p.AgentConfig.Effort, Capabilities: string(capabilities),
		TimeLimitMinutes: int64(p.TimeLimitMinutes), CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt,
	})
	if isSQLiteUnique(err) {
		return errors.Errorf("insert reviewer %q: %w", p.Name, domain.ErrDuplicateReviewerName)
	}
	return err
}

// UpdateReviewerProfile rewrites a custom reviewer's settings, reporting false
// when it no longer exists. Its scope never changes.
func (s *Store) UpdateReviewerProfile(ctx context.Context, p domain.ReviewerProfile) (bool, error) {
	capabilities, err := json.Marshal(p.Capabilities)
	if err != nil {
		return false, errors.Errorf("encode reviewer capabilities: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.UpdateReviewerProfile(ctx, gen.UpdateReviewerProfileParams{
		Name: p.Name, Instructions: p.Instructions, Harness: p.Harness, Model: p.AgentConfig.Model,
		Effort: p.AgentConfig.Effort, Capabilities: string(capabilities),
		TimeLimitMinutes: int64(p.TimeLimitMinutes), UpdatedAt: p.UpdatedAt, ID: p.ID,
	})
	if isSQLiteUnique(err) {
		return false, errors.Errorf("update reviewer %q: %w", p.Name, domain.ErrDuplicateReviewerName)
	}
	return n > 0, err
}

// DeleteReviewerProfile removes a custom reviewer. Its past runs stay.
func (s *Store) DeleteReviewerProfile(ctx context.Context, id string) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.DeleteReviewerProfile(ctx, id)
	return n > 0, err
}

// GetReviewerProfile returns one custom reviewer, ok=false if none.
func (s *Store) GetReviewerProfile(ctx context.Context, id string) (domain.ReviewerProfile, bool, error) {
	row, err := s.qr.GetReviewerProfile(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.ReviewerProfile{}, false, nil
	}
	if err != nil {
		return domain.ReviewerProfile{}, false, errors.Errorf("get reviewer %s: %w", id, err)
	}
	p, err := reviewerProfileFromRow(row)
	return p, err == nil, err
}

// ListReviewerProfiles returns every custom reviewer, ordered by name.
func (s *Store) ListReviewerProfiles(ctx context.Context) ([]domain.ReviewerProfile, error) {
	rows, err := s.qr.ListReviewerProfiles(ctx)
	if err != nil {
		return nil, errors.Errorf("list reviewers: %w", err)
	}
	out := make([]domain.ReviewerProfile, 0, len(rows))
	for _, row := range rows {
		p, err := reviewerProfileFromRow(row)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// ListProjectReviewers returns the modes a project has saved, by reviewer id.
func (s *Store) ListProjectReviewers(ctx context.Context, id domain.ProjectID) (map[string]domain.ReviewerMode, error) {
	rows, err := s.qr.ListProjectReviewers(ctx, id)
	if err != nil {
		return nil, errors.Errorf("list reviewers of project %s: %w", id, err)
	}
	out := make(map[string]domain.ReviewerMode, len(rows))
	for _, row := range rows {
		out[row.ProfileID] = row.Mode
	}
	return out, nil
}

// SetProjectReviewer turns a reviewer on in a project with the given mode.
func (s *Store) SetProjectReviewer(ctx context.Context, id domain.ProjectID, profileID string, mode domain.ReviewerMode) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.SetProjectReviewer(ctx, gen.SetProjectReviewerParams{ProjectID: id, ProfileID: profileID, Mode: mode})
}

// DeleteProjectReviewer turns a reviewer off in a project.
func (s *Store) DeleteProjectReviewer(ctx context.Context, id domain.ProjectID, profileID string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.DeleteProjectReviewer(ctx, gen.DeleteProjectReviewerParams{ProjectID: id, ProfileID: profileID})
}

func reviewerProfileFromRow(r gen.ReviewerProfile) (domain.ReviewerProfile, error) {
	p := domain.ReviewerProfile{
		ID: r.ID, Name: r.Name, Instructions: r.Instructions, Harness: r.Harness,
		AgentConfig:      domain.AgentConfig{Model: r.Model, Effort: r.Effort},
		TimeLimitMinutes: int(r.TimeLimitMinutes), CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
	}
	if r.ProjectID != nil {
		p.ProjectID = *r.ProjectID
	}
	if err := json.Unmarshal([]byte(r.Capabilities), &p.Capabilities); err != nil {
		return domain.ReviewerProfile{}, errors.Errorf("decode capabilities of reviewer %s: %w", r.ID, err)
	}
	return p, nil
}
