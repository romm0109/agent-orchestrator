package store

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// ListPlugins returns every plugin the user has decided about.
func (s *Store) ListPlugins(ctx context.Context) ([]domain.PluginRecord, error) {
	rows, err := s.qr.ListPlugins(ctx)
	if err != nil {
		return nil, errors.Errorf("list plugins: %w", err)
	}
	out := make([]domain.PluginRecord, 0, len(rows))
	for i := range rows {
		rec, err := pluginFromRow(&rows[i])
		if err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, nil
}

// GetPlugin returns one plugin's record, or false when there is none.
func (s *Store) GetPlugin(ctx context.Context, id domain.PluginID) (domain.PluginRecord, bool, error) {
	row, err := s.qr.GetPlugin(ctx, string(id))
	if errors.Is(err, sql.ErrNoRows) {
		return domain.PluginRecord{}, false, nil
	}
	if err != nil {
		return domain.PluginRecord{}, false, errors.Errorf("get plugin %s: %w", id, err)
	}
	rec, err := pluginFromRow(&row)
	return rec, err == nil, err
}

// PutPlugin saves a plugin's record.
func (s *Store) PutPlugin(ctx context.Context, rec domain.PluginRecord) error {
	uses, err := json.Marshal(rec.ApprovedUses)
	if err != nil {
		return errors.Errorf("put plugin %s: %w", rec.ID, err)
	}
	projects, err := json.Marshal(append([]domain.ProjectID{}, rec.ProjectIDs...))
	if err != nil {
		return errors.Errorf("put plugin %s: %w", rec.ID, err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.PutPlugin(ctx, gen.PutPluginParams{
		ID: string(rec.ID), Enabled: rec.Enabled, ApprovedHash: rec.ApprovedHash, ApprovedUses: string(uses),
		AllProjects: rec.AllProjects, ProjectIds: string(projects), ReloadOnSave: rec.ReloadOnSave, UpdatedAt: rec.UpdatedAt,
	}); err != nil {
		return errors.Errorf("put plugin %s: %w", rec.ID, err)
	}
	return nil
}

// DeletePlugin removes a plugin's record and everything it saved.
func (s *Store) DeletePlugin(ctx context.Context, id domain.PluginID) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "delete plugin", func(q *gen.Queries) error {
		if err := q.DeletePluginValues(ctx, string(id)); err != nil {
			return err
		}
		if err := q.DeletePluginWorkflows(ctx, string(id)); err != nil {
			return err
		}
		if err := q.DeletePluginSeen(ctx, string(id)); err != nil {
			return err
		}
		return q.DeletePlugin(ctx, string(id))
	})
}

// PluginValue returns a value the plugin saved, or false when there is none.
func (s *Store) PluginValue(ctx context.Context, id domain.PluginID, key string) (json.RawMessage, bool, error) {
	value, err := s.qr.GetPluginValue(ctx, gen.GetPluginValueParams{PluginID: string(id), Key: key})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.Errorf("plugin value: %w", err)
	}
	return json.RawMessage(value), true, nil
}

// PluginKeys returns the names of everything the plugin saved.
func (s *Store) PluginKeys(ctx context.Context, id domain.PluginID) ([]string, error) {
	keys, err := s.qr.ListPluginKeys(ctx, string(id))
	if err != nil {
		return nil, errors.Errorf("plugin keys: %w", err)
	}
	return keys, nil
}

// SetPluginValue saves a value, or returns ErrPluginStorageFull.
func (s *Store) SetPluginValue(ctx context.Context, id domain.PluginID, key string, value json.RawMessage) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "set plugin value", func(q *gen.Queries) error {
		size, err := q.PluginValuesSize(ctx, gen.PluginValuesSizeParams{PluginID: string(id), ExceptKey: key})
		if err != nil {
			return err
		}
		if size+int64(len(key)+len(value)) > domain.PluginStorageLimit {
			return domain.ErrPluginStorageFull
		}
		return q.PutPluginValue(ctx, gen.PutPluginValueParams{PluginID: string(id), Key: key, Value: string(value)})
	})
}

// DeletePluginValue removes a saved value; removing one that is not there is fine.
func (s *Store) DeletePluginValue(ctx context.Context, id domain.PluginID, key string) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if err := s.qw.DeletePluginValue(ctx, gen.DeletePluginValueParams{PluginID: string(id), Key: key}); err != nil {
		return errors.Errorf("delete plugin value: %w", err)
	}
	return nil
}

func pluginFromRow(row *gen.Plugin) (domain.PluginRecord, error) {
	rec := domain.PluginRecord{
		ID: domain.PluginID(row.ID), Enabled: row.Enabled, ApprovedHash: row.ApprovedHash,
		AllProjects: row.AllProjects, ReloadOnSave: row.ReloadOnSave, UpdatedAt: row.UpdatedAt,
	}
	if err := json.Unmarshal([]byte(row.ApprovedUses), &rec.ApprovedUses); err != nil {
		return rec, errors.Errorf("plugin %s uses: %w", row.ID, err)
	}
	if err := json.Unmarshal([]byte(row.ProjectIds), &rec.ProjectIDs); err != nil {
		return rec, errors.Errorf("plugin %s projects: %w", row.ID, err)
	}
	return rec, nil
}
