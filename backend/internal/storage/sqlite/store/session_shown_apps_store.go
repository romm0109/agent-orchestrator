package store

import (
	"context"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// SetSessionShownApps records the workers whose apps are open beside a session's chat.
func (s *Store) SetSessionShownApps(ctx context.Context, id domain.SessionID, shown []domain.SessionID) error {
	if shown == nil {
		shown = []domain.SessionID{}
	}
	list, err := json.Marshal(shown)
	if err != nil {
		return errors.Errorf("encode the apps shown in %s: %w", id, err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.SetSessionShownApps(ctx, gen.SetSessionShownAppsParams{SessionID: string(id), Shown: string(list)}); err != nil {
		return errors.Errorf("record the apps shown in %s: %w", id, err)
	}
	return nil
}

// ListSessionShownApps returns every session that shows workers' apps.
func (s *Store) ListSessionShownApps(ctx context.Context) (map[domain.SessionID]domain.ShownApps, error) {
	rows, err := s.qr.ListSessionShownApps(ctx)
	if err != nil {
		return nil, errors.Errorf("list the apps shown in sessions: %w", err)
	}
	out := make(map[domain.SessionID]domain.ShownApps, len(rows))
	for _, row := range rows {
		shown := domain.ShownApps{Revision: row.Revision}
		if err := json.Unmarshal([]byte(row.Shown), &shown.Sessions); err != nil {
			return nil, errors.Errorf("read the apps shown in %s: %w", row.SessionID, err)
		}
		out[domain.SessionID(row.SessionID)] = shown
	}
	return out, nil
}
