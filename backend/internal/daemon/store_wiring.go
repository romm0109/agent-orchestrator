package daemon

import (
	"context"
	"log/slog"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
)

const postgresStartTimeout = time.Minute

// openStore opens the durable store. A database that a newer AO already
// migrated is refused (sqlite.ErrSchemaNewer) so an older build never runs
// against a schema it does not know. AO_ALLOW_NEWER_SCHEMA turns that refusal
// off for developers who switch branches on a shared data dir; the override is
// announced on every start so it cannot stay on unnoticed.
//
// With AO_POSTGRES_URL set, the store keeps a full copy in Postgres. The returned channel closes when another
// PullCrew took that database over, and the daemon must stop then.
func openStore(ctx context.Context, cfg config.Config, log *slog.Logger) (*sqlite.Store, <-chan struct{}, error) {
	if cfg.AllowNewerSchema {
		log.Warn("AO_ALLOW_NEWER_SCHEMA is set: opening the database even if a newer AO migrated it; this build may misread or corrupt the newer schema")
	}
	if cfg.PostgresURL == "" {
		store, err := sqlite.OpenWithSchemaPolicy(cfg.DataDir, cfg.AllowNewerSchema)
		if err != nil {
			return nil, nil, errors.Errorf("open store: %w", err)
		}
		return store, nil, nil
	}
	store, mirror, err := sqlite.OpenWithPostgres(ctx, cfg.DataDir, cfg.AllowNewerSchema, sqlite.PostgresOptions{
		URL: cfg.PostgresURL, Schema: cfg.PostgresSchema, StartTimeout: postgresStartTimeout, Log: log,
	})
	if err != nil {
		return nil, nil, errors.Errorf("open store: %w", err)
	}
	return store, mirror.Lost(), nil
}
