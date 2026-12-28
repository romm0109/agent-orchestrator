package store

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListWorkerQuestionScopes returns since when each project's pull request setting is on, and, under an empty id, since when workers are asked at all.
func (s *Store) ListWorkerQuestionScopes(ctx context.Context) (map[domain.ProjectID]time.Time, error) {
	rows, err := s.qr.ListWorkerQuestionScopes(ctx)
	if err != nil {
		return nil, errors.Errorf("list worker question scopes: %w", err)
	}
	out := make(map[domain.ProjectID]time.Time, len(rows))
	for _, row := range rows {
		out[domain.ProjectID(row.Scope)] = row.Since
	}
	return out, nil
}

// StartWorkerQuestionScope covers the scope's turns that end after since.
func (s *Store) StartWorkerQuestionScope(ctx context.Context, scope domain.ProjectID, since time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.StartWorkerQuestionScope(ctx, gen.StartWorkerQuestionScopeParams{Scope: string(scope), Since: since.UTC()}); err != nil {
		return errors.Errorf("start worker question scope %q: %w", scope, err)
	}
	return nil
}

// StopWorkerQuestionScope forgets a scope.
func (s *Store) StopWorkerQuestionScope(ctx context.Context, scope domain.ProjectID) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.StopWorkerQuestionScope(ctx, string(scope)); err != nil {
		return errors.Errorf("stop worker question scope %q: %w", scope, err)
	}
	return nil
}

// ListWorkerQuestions returns every worker's question, keyed by session.
func (s *Store) ListWorkerQuestions(ctx context.Context) (map[domain.SessionID]domain.WorkerQuestion, error) {
	rows, err := s.qr.ListWorkerQuestions(ctx)
	if err != nil {
		return nil, errors.Errorf("list worker questions: %w", err)
	}
	out := make(map[domain.SessionID]domain.WorkerQuestion, len(rows))
	for _, row := range rows {
		id := domain.SessionID(row.SessionID)
		out[id] = domain.WorkerQuestion{
			SessionID: id, AskedAt: timeFromNull(row.AskedAt), Waits: int(row.Waits), SettledAt: timeFromNull(row.SettledAt),
			RemindedAt: timeFromNull(row.RemindedAt), NotifiedAt: timeFromNull(row.NotifiedAt),
			SkippedAt: timeFromNull(row.SkippedAt), Changes: row.Changes,
		}
	}
	return out, nil
}

// PutWorkerQuestion stores a worker's question and keeps its skip.
func (s *Store) PutWorkerQuestion(ctx context.Context, q domain.WorkerQuestion) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.PutWorkerQuestion(ctx, gen.PutWorkerQuestionParams{
		SessionID: string(q.SessionID), AskedAt: timeToNullTime(q.AskedAt.UTC()), Waits: int64(q.Waits), SettledAt: timeToNullTime(q.SettledAt.UTC()),
		RemindedAt: timeToNullTime(q.RemindedAt.UTC()), NotifiedAt: timeToNullTime(q.NotifiedAt.UTC()), Changes: q.Changes,
	}); err != nil {
		return errors.Errorf("record worker question of %s: %w", q.SessionID, err)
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
