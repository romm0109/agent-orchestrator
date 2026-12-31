// Package postgres keeps a full copy of ao.db in a Postgres database.
//
// The daemon keeps reading and writing SQLite. Temporary triggers on its writer
// connection note every changed row in an outbox, and a loop copies those rows
// to Postgres right after. A daemon that starts with no ao.db builds it from
// Postgres, so the disk can be thrown away.
package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"

	_ "modernc.org/sqlite" // the driver used to read and rebuild ao.db
)

const (
	defaultSchema  = "pullcrew"
	copyInterval   = 500 * time.Millisecond
	seenInterval   = 10 * time.Second
	ownerTimeout   = 30 * time.Second
	maxRetryDelay  = 30 * time.Second
	batchRows      = 2000
	connectTimeout = 10 * time.Second
	copyTimeout    = 5 * time.Minute
	closeTimeout   = 15 * time.Second
)

// ErrTakenOver means another PullCrew now uses the database.
var ErrTakenOver = errors.New("another PullCrew took over this Postgres database")

// Options says where the copy lives.
type Options struct {
	URL string
	// Schema is the Postgres schema that holds the tables. Empty means "pullcrew".
	Schema string
	// StartTimeout bounds the wait for a Postgres that does not answer yet.
	StartTimeout time.Duration
	// OwnerTimeout is how long a silent owner keeps the database. Zero means 30 seconds.
	OwnerTimeout time.Duration
	Log          *slog.Logger
}

// Mirror copies one ao.db to one Postgres schema.
type Mirror struct {
	opts    Options
	config  *pgx.ConnConfig
	conn    *pgx.Conn
	dbPath  string
	owner   string
	epoch   string
	reader  *sql.DB
	writer  *sql.DB
	tables  map[string]table
	stored  string
	full    bool
	lost    chan struct{}
	stop    context.CancelFunc
	stopped chan struct{}
}

type meta struct {
	epoch    string
	owner    string
	position int64
	schema   string
	silent   bool
}

func token() string { return strings.ToLower(rand.Text()) }

// Prepare connects, waits until no other PullCrew uses the database, and makes sure dataDir holds the
// ao.db to continue with: it builds the file from Postgres when it is missing or belongs to other data.
// The caller must hold the data directory's lock.
func Prepare(ctx context.Context, dataDir string, opts Options) (*Mirror, error) {
	if opts.Schema == "" {
		opts.Schema = defaultSchema
	}
	if opts.OwnerTimeout == 0 {
		opts.OwnerTimeout = ownerTimeout
	}
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	config, err := pgx.ParseConfig(opts.URL)
	if err != nil {
		return nil, errors.Errorf("read the Postgres address: %w", err)
	}
	config.ConnectTimeout = connectTimeout
	config.DefaultQueryExecMode = pgx.QueryExecModeExec
	if config.RuntimeParams["application_name"] == "" {
		config.RuntimeParams["application_name"] = "pullcrew"
	}
	m := &Mirror{opts: opts, config: config, dbPath: filepath.Join(dataDir, "ao.db"), owner: token(), lost: make(chan struct{})}
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, errors.Errorf("create data dir: %w", err)
	}
	if err := m.prepare(ctx); err != nil {
		m.disconnect()
		return nil, err
	}
	return m, nil
}

func (m *Mirror) prepare(ctx context.Context) error {
	if err := m.connectAtStart(ctx); err != nil {
		return err
	}
	local, err := readLocalState(ctx, m.dbPath)
	if err != nil {
		return err
	}
	remote, err := m.claim(ctx, local.owner)
	if err != nil {
		return err
	}
	m.stored, m.epoch = remote.schema, remote.epoch
	switch {
	case remote.schema == "":
		m.full = true
		if !local.exists {
			return nil
		}
		m.opts.Log.Info("postgres: the database is empty; everything in ao.db will be copied to it")
		return nil
	case local.exists && local.epoch == remote.epoch && (local.detached || local.sequence >= remote.position):
		m.full = local.detached
		return nil
	default:
		return m.restore(ctx, remote, local.exists)
	}
}

func (m *Mirror) connect(ctx context.Context) error {
	if m.conn != nil && !m.conn.IsClosed() {
		return nil
	}
	conn, err := pgx.ConnectConfig(ctx, m.config)
	if err != nil {
		return errors.Errorf("connect to Postgres: %w", err)
	}
	m.conn = conn
	return nil
}

func (m *Mirror) disconnect() {
	if m.conn == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_ = m.conn.Close(ctx)
	m.conn = nil
}

func (m *Mirror) connectAtStart(ctx context.Context) error {
	deadline := time.Now().Add(m.opts.StartTimeout)
	for {
		err := m.connect(ctx)
		if err == nil || ctx.Err() != nil || time.Now().After(deadline) {
			return err
		}
		m.opts.Log.Warn("postgres: not reachable yet; trying again", "error", err)
		if !sleep(ctx, 2*time.Second) {
			return ctx.Err()
		}
	}
}

func sleep(ctx context.Context, wait time.Duration) bool {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (m *Mirror) metaName() string { return pgx.Identifier{m.opts.Schema, metaTable}.Sanitize() }

func (m *Mirror) createMeta(ctx context.Context) error {
	var exists bool
	if err := m.conn.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, m.metaName()).Scan(&exists); err != nil {
		return errors.Errorf("look for PullCrew's tables in Postgres: %w", err)
	}
	if exists {
		return nil
	}
	var hasSchema bool
	if err := m.conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, m.opts.Schema).Scan(&hasSchema); err != nil {
		return errors.Errorf("look for the Postgres schema: %w", err)
	}
	if !hasSchema {
		if _, err := m.conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+pgx.Identifier{m.opts.Schema}.Sanitize()); err != nil {
			return errors.Errorf("create the Postgres schema %q (or ask its administrator to create it for this user): %w", m.opts.Schema, err)
		}
	}
	if _, err := m.conn.Exec(ctx, "CREATE TABLE IF NOT EXISTS "+m.metaName()+` (
	id integer PRIMARY KEY CHECK (id = 1),
	epoch text NOT NULL,
	owner text NOT NULL,
	position bigint NOT NULL,
	sequences text NOT NULL,
	sqlite_schema text NOT NULL,
	seen_at timestamptz NOT NULL,
	changed_at timestamptz NOT NULL)`); err != nil {
		return errors.Errorf("create PullCrew's tables in Postgres: %w", err)
	}
	_, err := m.conn.Exec(ctx, "INSERT INTO "+m.metaName()+` VALUES (1, $1, '', 0, '{}', '', now(), now()) ON CONFLICT (id) DO NOTHING`, token())
	return err
}

// claim makes this daemon the only writer. It waits for another live one to stop, but not for this disk's own last run.
func (m *Mirror) claim(ctx context.Context, previous string) (meta, error) {
	if err := m.createMeta(ctx); err != nil {
		return meta{}, err
	}
	deadline := time.Now().Add(2 * m.opts.OwnerTimeout)
	for {
		var found meta
		if err := m.conn.QueryRow(ctx, "SELECT epoch, owner, position, sqlite_schema, seen_at < now() - $1::float8 * interval '1 second' FROM "+m.metaName(), m.opts.OwnerTimeout.Seconds()).
			Scan(&found.epoch, &found.owner, &found.position, &found.schema, &found.silent); err != nil {
			return meta{}, errors.Errorf("read PullCrew's state in Postgres: %w", err)
		}
		if found.owner == "" || found.owner == previous || found.silent {
			tag, err := m.conn.Exec(ctx, "UPDATE "+m.metaName()+" SET owner = $1, seen_at = now() WHERE owner = $2", m.owner, found.owner)
			if err != nil {
				return meta{}, errors.Errorf("take over the Postgres database: %w", err)
			}
			if tag.RowsAffected() == 1 {
				return found, nil
			}
			continue
		}
		if time.Now().After(deadline) {
			return meta{}, errors.Errorf("another PullCrew is using this Postgres database (schema %q); stop it, or set AO_POSTGRES_SCHEMA to another name", m.opts.Schema)
		}
		m.opts.Log.Info("postgres: waiting for another PullCrew to stop using the database")
		if !sleep(ctx, min(2*time.Second, m.opts.OwnerTimeout)) {
			return meta{}, ctx.Err()
		}
	}
}

// InstallTriggers records every later write of conn. The daemon's one writer connection calls it when it opens.
func (m *Mirror) InstallTriggers(ctx context.Context, conn driver.ExecerContext) error {
	_, err := conn.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+outboxTable+" (id INTEGER PRIMARY KEY AUTOINCREMENT, tbl TEXT NOT NULL, row_key NOT NULL)", nil)
	if err != nil {
		return errors.Errorf("create the Postgres outbox: %w", err)
	}
	for _, t := range m.tables {
		for _, statement := range t.triggers() {
			if _, err := conn.ExecContext(ctx, statement, nil); err != nil {
				return errors.Errorf("watch %s for Postgres: %w", t.Name, err)
			}
		}
	}
	return nil
}

// LoadTables reads ao.db's tables. It reports false when there is no file yet.
func (m *Mirror) LoadTables(ctx context.Context) (bool, error) {
	if info, err := os.Stat(m.dbPath); errors.Is(err, os.ErrNotExist) || (err == nil && info.Size() == 0) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	db, err := openFile(m.dbPath, "?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return false, err
	}
	defer func() { _ = db.Close() }()
	found, err := readSchema(ctx, db)
	if err != nil {
		return false, err
	}
	m.setTables(found)
	return true, nil
}

func (m *Mirror) setTables(s schema) {
	m.tables = make(map[string]table, len(s.Tables))
	for _, t := range s.Tables {
		m.tables[t.Name] = t
	}
}

// Start copies everything when needed and then keeps copying changes until Close. writer is the daemon's one
// writer connection. It must already have its triggers, and full must be set when it wrote anything before them.
func (m *Mirror) Start(ctx context.Context, writer *sql.DB, full bool) error {
	m.writer = writer
	reader, err := openFile(m.dbPath, "?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	m.reader = reader
	current, err := readSchema(ctx, reader)
	if err != nil {
		return err
	}
	text, err := json.Marshal(current)
	if err != nil {
		return err
	}
	if full || m.full || string(text) != m.stored {
		started := time.Now()
		m.opts.Log.Info("postgres: copying everything")
		m.setTables(current)
		if err := m.copyAll(ctx, current, string(text)); err != nil {
			return errors.Errorf("copy the database to Postgres: %w", err)
		}
		m.opts.Log.Info("postgres: copied everything", "duration", time.Since(started))
	} else if err := m.copyChanges(ctx); err != nil {
		return errors.Errorf("copy the last changes to Postgres: %w", err)
	}
	if err := saveLocalState(ctx, writer, m.epoch, m.owner); err != nil {
		return err
	}
	loopCtx, stop := context.WithCancel(context.Background())
	m.stop, m.stopped = stop, make(chan struct{})
	go m.loop(loopCtx)
	return nil
}

// Lost is closed when another PullCrew took the database over. The daemon must stop: its later writes are not copied.
func (m *Mirror) Lost() <-chan struct{} { return m.lost }

func (m *Mirror) loop(ctx context.Context) {
	defer close(m.stopped)
	seen, delay := time.Now(), copyInterval
	var failingSince, warned time.Time
	for sleep(ctx, delay) {
		err := m.tick(ctx, &seen)
		switch {
		case err == nil:
			if !failingSince.IsZero() {
				m.opts.Log.Info("postgres: copying again", "after", time.Since(failingSince).Round(time.Second))
			}
			failingSince, delay = time.Time{}, copyInterval
		case errors.Is(err, ErrTakenOver):
			m.opts.Log.Error("postgres: another PullCrew took over this database; stopping")
			close(m.lost)
			return
		case ctx.Err() != nil:
			return
		default:
			m.disconnect()
			if failingSince.IsZero() {
				failingSince, warned = time.Now(), time.Time{}
			}
			if time.Since(warned) > time.Minute {
				warned = time.Now()
				m.opts.Log.Error("postgres: changes are not copied; they wait on this disk and copying is tried again", "error", err)
			}
			delay = min(delay*2, maxRetryDelay)
		}
	}
}

func (m *Mirror) tick(ctx context.Context, seen *time.Time) error {
	var waiting bool
	if err := m.reader.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM "+outboxTable+")").Scan(&waiting); err != nil {
		return errors.Errorf("read the Postgres outbox: %w", err)
	}
	if waiting {
		if err := m.copyChanges(ctx); err != nil {
			return err
		}
		*seen = time.Now()
		return nil
	}
	if time.Since(*seen) < min(seenInterval, m.opts.OwnerTimeout/3) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, connectTimeout)
	defer cancel()
	if err := m.connect(ctx); err != nil {
		return err
	}
	tag, err := m.conn.Exec(ctx, "UPDATE "+m.metaName()+" SET seen_at = now() WHERE owner = $1", m.owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTakenOver
	}
	*seen = time.Now()
	return nil
}

// Close copies what is left and lets another PullCrew use the database at once. Call it before the store closes.
func (m *Mirror) Close() error {
	if m.stop != nil {
		m.stop()
		<-m.stopped
	}
	ctx, cancel := context.WithTimeout(context.Background(), closeTimeout)
	defer cancel()
	var err error
	select {
	case <-m.lost:
	default:
		if m.stop != nil {
			err = m.copyChanges(ctx)
		}
		if err == nil && m.connect(ctx) == nil {
			_, err = m.conn.Exec(ctx, "UPDATE "+m.metaName()+" SET owner = '' WHERE owner = $1", m.owner)
		}
	}
	m.disconnect()
	if m.reader != nil {
		err = errors.Join(err, m.reader.Close())
	}
	if err != nil {
		return errors.Errorf("finish the Postgres copy: %w", err)
	}
	return nil
}

func openFile(path, params string) (*sql.DB, error) {
	file := url.URL{Path: path}
	db, err := sql.Open("sqlite", "file:"+file.EscapedPath()+params)
	if err != nil {
		return nil, errors.Errorf("open %s: %w", filepath.Base(path), err)
	}
	db.SetMaxOpenConns(1)
	return db, nil
}

type localState struct {
	exists   bool
	epoch    string
	owner    string
	detached bool
	sequence int64
}

func readLocalState(ctx context.Context, path string) (localState, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || (err == nil && info.Size() == 0) {
		return localState{}, nil
	}
	if err != nil {
		return localState{}, errors.Errorf("inspect ao.db: %w", err)
	}
	state := localState{exists: true}
	db, err := openFile(path, "?_pragma=busy_timeout(5000)")
	if err != nil {
		return state, err
	}
	defer func() { _ = db.Close() }()
	var known bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name = ?)", stateTable).Scan(&known); err != nil {
		return state, errors.Errorf("read ao.db: %w", err)
	}
	if !known {
		return state, nil
	}
	if err := db.QueryRowContext(ctx, "SELECT epoch, owner, detached, COALESCE((SELECT seq FROM sqlite_sequence WHERE name = ?), 0) FROM "+stateTable, outboxTable).
		Scan(&state.epoch, &state.owner, &state.detached, &state.sequence); err != nil {
		return state, errors.Errorf("read ao.db's Postgres state: %w", err)
	}
	return state, nil
}

func saveLocalState(ctx context.Context, db *sql.DB, epoch, owner string) error {
	if _, err := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS "+stateTable+" (id INTEGER PRIMARY KEY CHECK (id = 1), epoch TEXT NOT NULL, owner TEXT NOT NULL, detached INTEGER NOT NULL)"); err != nil {
		return errors.Errorf("create ao.db's Postgres state: %w", err)
	}
	if _, err := db.ExecContext(ctx, "INSERT INTO "+stateTable+" VALUES (1, ?, ?, 0) ON CONFLICT (id) DO UPDATE SET epoch = excluded.epoch, owner = excluded.owner, detached = 0", epoch, owner); err != nil {
		return errors.Errorf("save ao.db's Postgres state: %w", err)
	}
	return nil
}

// Detach notes that ao.db is used without Postgres, so the next start with Postgres copies everything again.
func Detach(ctx context.Context, db *sql.DB) error {
	var known bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM sqlite_master WHERE name = ?)", stateTable).Scan(&known); err != nil || !known {
		return err
	}
	_, err := db.ExecContext(ctx, "UPDATE "+stateTable+" SET detached = 1 WHERE detached = 0")
	return err
}

func asidePath(path string) string {
	return fmt.Sprintf("%s.before-postgres-%s", path, time.Now().UTC().Format("20060102-150405"))
}
