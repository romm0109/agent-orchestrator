package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// GetDockerSetup returns a project's Docker setup, empty when it has none.
func (s *Store) GetDockerSetup(ctx context.Context, id domain.ProjectID) (domain.DockerSetupRecord, error) {
	rec := domain.DockerSetupRecord{ProjectID: id}
	row, err := s.qr.GetDockerSetup(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return rec, nil
	}
	if err != nil {
		return rec, errors.Errorf("get Docker setup of %s: %w", id, err)
	}
	rec.ApprovedAt, rec.ProposedAt, rec.ProposedBy = row.ApprovedAt.Time, row.ProposedAt.Time, domain.SessionID(row.ProposedBy)
	for _, column := range []struct {
		value  sql.NullString
		target any
	}{{row.Approved, &rec.Approved}, {row.Proposed, &rec.Proposed}, {row.Tried, &rec.Try}} {
		if !column.value.Valid {
			continue
		}
		if err := json.Unmarshal([]byte(column.value.String), column.target); err != nil {
			return rec, errors.Errorf("decode Docker setup of %s: %w", id, err)
		}
	}
	return rec, nil
}

// ProposeDockerSetup saves a setup that waits for the user, replacing the last one.
func (s *Store) ProposeDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup, by domain.SessionID, at time.Time) error {
	proposed, err := jsonColumn(setup)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.ProposeDockerSetup(ctx, gen.ProposeDockerSetupParams{
		ProjectID: string(id), Proposed: proposed, ProposedBy: string(by), ProposedAt: sql.NullTime{Time: at, Valid: true},
	})
}

// ApproveDockerSetup approves the proposed setup, reporting false when it is no longer the one given.
func (s *Store) ApproveDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup, at time.Time) (bool, error) {
	expected, err := jsonColumn(setup)
	if err != nil {
		return false, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.ApproveDockerSetup(ctx, gen.ApproveDockerSetupParams{
		ApprovedAt: sql.NullTime{Time: at, Valid: true}, ProjectID: string(id), Expected: expected,
	})
	return n > 0, err
}

// DeclineDockerSetup drops the proposed setup, reporting false when it is no longer the one given.
func (s *Store) DeclineDockerSetup(ctx context.Context, id domain.ProjectID, setup domain.DockerSetup) (bool, error) {
	expected, err := jsonColumn(setup)
	if err != nil {
		return false, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.DeclineDockerSetup(ctx, gen.DeclineDockerSetupParams{ProjectID: string(id), Expected: expected})
	return n > 0, err
}

// SaveDockerTry saves the last try-out of a project's setup.
func (s *Store) SaveDockerTry(ctx context.Context, id domain.ProjectID, try domain.DockerTry) error {
	tried, err := jsonColumn(try)
	if err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.SaveDockerTry(ctx, gen.SaveDockerTryParams{ProjectID: string(id), Tried: tried})
}

func jsonColumn(value any) (sql.NullString, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return sql.NullString{}, errors.Errorf("encode Docker setup: %w", err)
	}
	return sql.NullString{String: string(data), Valid: true}, nil
}
