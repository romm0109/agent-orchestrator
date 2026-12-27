package store

import (
	"context"
	"database/sql"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// SetDockerWait records why a Docker worker's container does not run.
func (s *Store) SetDockerWait(ctx context.Context, wait domain.DockerWait) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.SetDockerWait(ctx, gen.SetDockerWaitParams{
		SessionID: string(wait.SessionID), Reason: string(wait.Reason), Detail: wait.Detail,
		Setup: wait.Setup, Resume: string(wait.Resume), Since: wait.Since.UTC(),
	}); err != nil {
		return errors.Errorf("record why %s waits for Docker: %w", wait.SessionID, err)
	}
	return nil
}

// DeleteDockerWait records that a Docker worker's container may run again.
func (s *Store) DeleteDockerWait(ctx context.Context, id domain.SessionID) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.DeleteDockerWait(ctx, string(id)); err != nil {
		return errors.Errorf("end the Docker wait of %s: %w", id, err)
	}
	return nil
}

// GetDockerWait reads why one Docker worker's container does not run.
func (s *Store) GetDockerWait(ctx context.Context, id domain.SessionID) (domain.DockerWait, bool, error) {
	row, err := s.qr.GetDockerWait(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.DockerWait{}, false, nil
	}
	if err != nil {
		return domain.DockerWait{}, false, errors.Errorf("read the Docker wait of %s: %w", id, err)
	}
	return dockerWait(row), true, nil
}

// ListDockerWaits returns the live Docker workers whose containers do not run.
func (s *Store) ListDockerWaits(ctx context.Context) ([]domain.DockerWait, error) {
	rows, err := s.qr.ListDockerWaits(ctx)
	if err != nil {
		return nil, errors.Errorf("list Docker waits: %w", err)
	}
	waits := make([]domain.DockerWait, 0, len(rows))
	for _, row := range rows {
		waits = append(waits, dockerWait(row))
	}
	return waits, nil
}

func dockerWait(row gen.DockerWait) domain.DockerWait {
	return domain.DockerWait{
		SessionID: domain.SessionID(row.SessionID), Reason: domain.DockerWaitReason(row.Reason), Detail: row.Detail,
		Setup: row.Setup, Resume: domain.DockerResume(row.Resume), Since: row.Since,
	}
}
