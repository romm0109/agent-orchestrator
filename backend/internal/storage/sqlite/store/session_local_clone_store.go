package store

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListSessionLocalClones returns the user's folders each session worked in, most recent first.
func (s *Store) ListSessionLocalClones(ctx context.Context) (map[domain.SessionID][]domain.LocalClone, error) {
	rows, err := s.qr.ListSessionLocalClones(ctx)
	if err != nil {
		return nil, errors.Errorf("list session local clones: %w", err)
	}
	out := make(map[domain.SessionID][]domain.LocalClone, len(rows))
	for _, row := range rows {
		id := domain.SessionID(row.SessionID)
		out[id] = append(out[id], domain.LocalClone{Path: row.Path, LastUsedAt: row.LastUsedAt})
	}
	return out, nil
}

// RecordSessionLocalClone stores when a session last worked in one of the user's folders.
func (s *Store) RecordSessionLocalClone(ctx context.Context, id domain.SessionID, path string, at time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.RecordSessionLocalClone(ctx, gen.RecordSessionLocalCloneParams{SessionID: string(id), Path: path, LastUsedAt: at.UTC()}); err != nil {
		return errors.Errorf("record local clone of session %s: %w", id, err)
	}
	return nil
}
