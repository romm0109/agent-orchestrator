package store

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListPullRequestReminderProjects returns when each project's reminders were turned on.
func (s *Store) ListPullRequestReminderProjects(ctx context.Context) (map[domain.ProjectID]time.Time, error) {
	rows, err := s.qr.ListPullRequestReminderProjects(ctx)
	if err != nil {
		return nil, errors.Errorf("list pull request reminder projects: %w", err)
	}
	out := make(map[domain.ProjectID]time.Time, len(rows))
	for _, row := range rows {
		out[domain.ProjectID(row.ProjectID)] = row.Since
	}
	return out, nil
}

// StartPullRequestReminders covers the project's turns that start after since.
func (s *Store) StartPullRequestReminders(ctx context.Context, id domain.ProjectID, since time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.StartPullRequestReminders(ctx, gen.StartPullRequestRemindersParams{ProjectID: string(id), Since: since.UTC()}); err != nil {
		return errors.Errorf("start pull request reminders of %s: %w", id, err)
	}
	return nil
}

// StopPullRequestReminders forgets when the project's reminders were turned on.
func (s *Store) StopPullRequestReminders(ctx context.Context, id domain.ProjectID) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.StopPullRequestReminders(ctx, string(id)); err != nil {
		return errors.Errorf("stop pull request reminders of %s: %w", id, err)
	}
	return nil
}

// ListPullRequestReminders returns every worker's reminder, keyed by session.
func (s *Store) ListPullRequestReminders(ctx context.Context) (map[domain.SessionID]domain.PullRequestReminder, error) {
	rows, err := s.qr.ListPullRequestReminders(ctx)
	if err != nil {
		return nil, errors.Errorf("list pull request reminders: %w", err)
	}
	out := make(map[domain.SessionID]domain.PullRequestReminder, len(rows))
	for _, row := range rows {
		id := domain.SessionID(row.SessionID)
		out[id] = domain.PullRequestReminder{
			SessionID: id, RemindedAt: timeFromNull(row.RemindedAt), NotifiedAt: timeFromNull(row.NotifiedAt),
			SkippedAt: timeFromNull(row.SkippedAt), Changes: row.Changes,
		}
	}
	return out, nil
}

// PutPullRequestReminder stores a worker's reminder and keeps its skip.
func (s *Store) PutPullRequestReminder(ctx context.Context, r domain.PullRequestReminder) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.PutPullRequestReminder(ctx, gen.PutPullRequestReminderParams{
		SessionID: string(r.SessionID), RemindedAt: timeToNullTime(r.RemindedAt.UTC()), NotifiedAt: timeToNullTime(r.NotifiedAt.UTC()), Changes: r.Changes,
	}); err != nil {
		return errors.Errorf("record pull request reminder of %s: %w", r.SessionID, err)
	}
	return nil
}

// SkipPullRequest records that a worker's changes need no pull request.
func (s *Store) SkipPullRequest(ctx context.Context, id domain.SessionID, at time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.SkipPullRequest(ctx, gen.SkipPullRequestParams{SessionID: string(id), SkippedAt: timeToNullTime(at.UTC())}); err != nil {
		return errors.Errorf("skip the pull request of %s: %w", id, err)
	}
	return nil
}
