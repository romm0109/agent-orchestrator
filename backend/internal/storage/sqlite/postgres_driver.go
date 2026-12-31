package sqlite

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync/atomic"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/postgres"
)

// watchedDriver opens connections with the triggers that record their writes for Postgres. They are
// temporary, so a connection the pool opens again needs them again.
type watchedDriver struct {
	driver   driver.Driver
	dsn      string
	mirror   *postgres.Mirror
	watching atomic.Bool
}

// newWatchedDriver watches from the first write, unless migrations will change the tables. Then startMirror
// watches after them and copies everything.
func newWatchedDriver(ctx context.Context, plain *sql.DB, dsn string, mirror *postgres.Mirror) (*watchedDriver, error) {
	defer func() { _ = plain.Close() }()
	w := &watchedDriver{driver: plain.Driver(), dsn: dsn, mirror: mirror}
	exists, err := mirror.LoadTables(ctx)
	if err != nil {
		return nil, err
	}
	if !exists {
		return w, nil
	}
	want, err := expectedMigrationVersion()
	if err != nil {
		return nil, err
	}
	var applied int64
	if err := plain.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied = 1`).Scan(&applied); err == nil {
		w.watching.Store(applied == want)
	}
	if !w.watching.Load() {
		// A start that stops between the migrations and the copy must copy everything the next time.
		return w, postgres.Detach(ctx, plain)
	}
	return w, nil
}

func (w *watchedDriver) Driver() driver.Driver { return w.driver }

func (w *watchedDriver) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := w.driver.Open(w.dsn)
	if err != nil {
		return nil, err
	}
	if w.watching.Load() {
		if err := w.watch(ctx, conn); err != nil {
			return nil, errors.Join(err, conn.Close())
		}
	}
	return conn, nil
}

func (w *watchedDriver) watch(ctx context.Context, conn any) error {
	execer, ok := conn.(driver.ExecerContext)
	if !ok {
		return errors.New("sqlite connection cannot run statements")
	}
	return w.mirror.InstallTriggers(ctx, execer)
}

// startMirror also reopens the readers' connections, so that a write through one of them is not missed.
func (w *watchedDriver) startMirror(ctx context.Context, writer, readers *sql.DB) error {
	full := !w.watching.Load()
	if full {
		if _, err := w.mirror.LoadTables(ctx); err != nil {
			return err
		}
		w.watching.Store(true)
		conn, err := writer.Conn(ctx)
		if err != nil {
			return err
		}
		watchErr := conn.Raw(func(raw any) error { return w.watch(ctx, raw) })
		if err := errors.Join(watchErr, conn.Close()); err != nil {
			return err
		}
		readers.SetMaxIdleConns(0)
		limitReaders(readers)
	}
	return w.mirror.Start(ctx, writer, full)
}
