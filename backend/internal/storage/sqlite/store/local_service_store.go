package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListLocalServices returns the services of every project, oldest first.
func (s *Store) ListLocalServices(ctx context.Context) ([]domain.LocalService, error) {
	rows, err := s.qr.ListLocalServices(ctx)
	if err != nil {
		return nil, errors.Errorf("list local services: %w", err)
	}
	out := make([]domain.LocalService, 0, len(rows))
	for _, row := range rows {
		service := domain.LocalService{ID: row.ID, ProjectID: domain.ProjectID(row.ProjectID), AskedBy: domain.SessionID(row.AskedBy), CreatedAt: row.CreatedAt}
		if err := json.Unmarshal([]byte(row.Config), &service.LocalServiceConfig); err != nil {
			return nil, errors.Errorf("decode local service %s: %w", row.ID, err)
		}
		out = append(out, service)
	}
	return out, nil
}

// AddLocalService saves a new service.
func (s *Store) AddLocalService(ctx context.Context, service domain.LocalService) error {
	config, err := json.Marshal(service.LocalServiceConfig)
	if err != nil {
		return errors.Errorf("encode local service: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.InsertLocalService(ctx, gen.InsertLocalServiceParams{
		ID: service.ID, ProjectID: string(service.ProjectID), Name: service.Name, Config: string(config), AskedBy: string(service.AskedBy), CreatedAt: service.CreatedAt,
	})
}

// UpdateLocalService replaces how a service runs and who asked for it, reporting false when it is gone.
func (s *Store) UpdateLocalService(ctx context.Context, service domain.LocalService) (bool, error) {
	config, err := json.Marshal(service.LocalServiceConfig)
	if err != nil {
		return false, errors.Errorf("encode local service: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	n, err := s.qw.UpdateLocalService(ctx, gen.UpdateLocalServiceParams{Name: service.Name, Config: string(config), AskedBy: string(service.AskedBy), ID: service.ID})
	return n > 0, err
}

// DeleteLocalService removes a service.
func (s *Store) DeleteLocalService(ctx context.Context, id string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.DeleteLocalService(ctx, id)
}

// GetLocalFolder returns what is known about a clone, empty when nothing is.
func (s *Store) GetLocalFolder(ctx context.Context, folder string) (domain.LocalFolderState, error) {
	var state domain.LocalFolderState
	raw, err := s.qr.GetLocalServiceFolder(ctx, folder)
	if errors.Is(err, sql.ErrNoRows) {
		return state, nil
	}
	if err != nil {
		return state, errors.Errorf("get local folder %s: %w", folder, err)
	}
	if err := json.Unmarshal([]byte(raw), &state); err != nil {
		return state, errors.Errorf("decode local folder %s: %w", folder, err)
	}
	return state, nil
}

// PutLocalFolder saves what is known about a clone.
func (s *Store) PutLocalFolder(ctx context.Context, folder string, state domain.LocalFolderState) error {
	raw, err := json.Marshal(state)
	if err != nil {
		return errors.Errorf("encode local folder: %w", err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.PutLocalServiceFolder(ctx, gen.PutLocalServiceFolderParams{Folder: folder, State: string(raw)})
}
