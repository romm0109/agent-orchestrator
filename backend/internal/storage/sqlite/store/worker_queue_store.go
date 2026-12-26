package store

import (
	"context"
	"database/sql"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// EnqueueWorker adds a session to the end of its project's queue. It reports
// false when the session already has a place, which it keeps.
func (s *Store) EnqueueWorker(ctx context.Context, item domain.WorkerQueueItem) (bool, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.InsertWorkerQueueItem(ctx, gen.InsertWorkerQueueItemParams{
		SessionID: string(item.SessionID), ProjectID: string(item.ProjectID), Kind: string(item.Kind),
		Payload: item.Payload, EnqueuedAt: item.EnqueuedAt.UTC(),
	})
	if err != nil {
		return false, errors.Errorf("queue worker %s: %w", item.SessionID, err)
	}
	return n > 0, nil
}

// UpdateWorkerQueueItem replaces a queued session's payload and failed mark.
func (s *Store) UpdateWorkerQueueItem(ctx context.Context, item domain.WorkerQueueItem) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if _, err := s.qw.UpdateWorkerQueueItem(ctx, gen.UpdateWorkerQueueItemParams{
		Payload: item.Payload, Failed: boolInt(item.Failed), SessionID: string(item.SessionID),
	}); err != nil {
		return errors.Errorf("update queued worker %s: %w", item.SessionID, err)
	}
	return nil
}

// DeleteWorkerQueueItem removes a session from its project's queue.
func (s *Store) DeleteWorkerQueueItem(ctx context.Context, id domain.SessionID) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.DeleteWorkerQueueItem(ctx, string(id)); err != nil {
		return errors.Errorf("unqueue worker %s: %w", id, err)
	}
	return nil
}

// GetWorkerQueueItem reads one session's queue entry, failed starts included.
func (s *Store) GetWorkerQueueItem(ctx context.Context, id domain.SessionID) (domain.WorkerQueueItem, bool, error) {
	row, err := s.qr.GetWorkerQueueItem(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.WorkerQueueItem{}, false, nil
	}
	if err != nil {
		return domain.WorkerQueueItem{}, false, errors.Errorf("read queued worker %s: %w", id, err)
	}
	return workerQueueItem(row), true, nil
}

// ListWorkerQueue returns everything the worker limits hold, oldest first.
func (s *Store) ListWorkerQueue(ctx context.Context) ([]domain.WorkerQueueItem, error) {
	rows, err := s.qr.ListWorkerQueue(ctx)
	if err != nil {
		return nil, errors.Errorf("list worker queue: %w", err)
	}
	items := make([]domain.WorkerQueueItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, workerQueueItem(row))
	}
	return items, nil
}

// ListBusyWorkers returns the project's workers that are starting or actively
// working. A start still waiting in the queue is not one of them.
func (s *Store) ListBusyWorkers(ctx context.Context, project domain.ProjectID) ([]domain.SessionID, error) {
	ids, err := s.qr.ListBusyWorkers(ctx, &project)
	if err != nil {
		return nil, errors.Errorf("list busy workers %s: %w", project, err)
	}
	return ids, nil
}

func workerQueueItem(row gen.WorkerQueue) domain.WorkerQueueItem {
	return domain.WorkerQueueItem{
		Seq: row.ID, SessionID: domain.SessionID(row.SessionID), ProjectID: domain.ProjectID(row.ProjectID),
		Kind: domain.WorkerQueueKind(row.Kind), Payload: row.Payload, Failed: row.Failed != 0, EnqueuedAt: row.EnqueuedAt,
	}
}
