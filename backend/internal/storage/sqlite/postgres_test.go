package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/postgres"
)

func postgresOptions(t *testing.T) postgres.Options {
	t.Helper()
	address := os.Getenv("AO_TEST_POSTGRES_URL")
	if address == "" {
		t.Skip("AO_TEST_POSTGRES_URL is not set")
	}
	name := fmt.Sprintf("test_%d", time.Now().UnixNano())
	t.Cleanup(func() {
		conn, err := pgx.Connect(context.Background(), address)
		if err == nil {
			_, _ = conn.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+name+" CASCADE")
			_ = conn.Close(context.Background())
		}
	})
	return postgres.Options{URL: address, Schema: name, OwnerTimeout: time.Second}
}

func openWithPostgres(t *testing.T, dir string, opts postgres.Options) (*Store, *postgres.Mirror) {
	t.Helper()
	store, mirror, err := OpenWithPostgres(context.Background(), dir, false, opts)
	if err != nil {
		t.Fatal(err)
	}
	return store, mirror
}

func runSQL(t *testing.T, dir string, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", databaseURI(dir)+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, statement := range statements {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
}

// dumpDatabase lists the schema and every row with its rowid and storage types.
func dumpDatabase(t *testing.T, dir string) map[string][]string {
	t.Helper()
	db, err := sql.Open("sqlite", databaseURI(dir)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	list := func(query string) []string {
		rows, err := db.Query(query)
		if err != nil {
			t.Fatalf("%s: %v", query, err)
		}
		defer func() { _ = rows.Close() }()
		var out []string
		for rows.Next() {
			var text string
			if err := rows.Scan(&text); err != nil {
				t.Fatal(err)
			}
			out = append(out, text)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	dump := map[string][]string{
		"schema":    list(`SELECT type || ' ' || name || ' ' || sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'postgres\_%' ESCAPE '\' ORDER BY type, name`),
		"sequences": list(`SELECT name || ' ' || seq FROM sqlite_sequence WHERE name <> 'postgres_outbox' ORDER BY name`),
		"version":   list(`SELECT user_version FROM pragma_user_version`),
	}
	for _, name := range list(`SELECT name FROM pragma_table_list WHERE schema = 'main' AND type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name NOT LIKE 'postgres\_%' ESCAPE '\'`) {
		var parts []string
		for _, column := range list(`SELECT name FROM pragma_table_info('` + name + `')`) {
			parts = append(parts, `typeof("`+column+`") || ':' || quote("`+column+`")`)
		}
		if !slices.Contains(list(`SELECT name FROM pragma_table_list WHERE wr = 1`), name) {
			parts = append(parts, "rowid")
		}
		dump[name] = list(`SELECT ` + strings.Join(parts, ` || '|' || `) + ` FROM "` + name + `" ORDER BY 1`)
	}
	return dump
}

func compareDumps(t *testing.T, want, got map[string][]string) {
	t.Helper()
	for name, rows := range want {
		if !slices.Equal(rows, got[name]) {
			t.Errorf("%s differs:\nwant %.2000q\ngot  %.2000q", name, rows, got[name])
		}
	}
	if len(want) != len(got) {
		t.Errorf("want %d tables, got %d", len(want), len(got))
	}
}

func TestPostgresRebuildsTheSameDatabaseOnAnEmptyDisk(t *testing.T) {
	opts := postgresOptions(t)
	first := t.TempDir()
	runOpen(t, first)
	runSQL(t, first,
		`INSERT INTO projects (id, path, display_name, registered_at) VALUES ('before', '/before', 'Before', '2026-01-02 03:04:05.123456789 +0000 UTC')`,
	)
	store, _ := openWithPostgres(t, first, opts)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, stop := openWatched(t, first, opts)
	for _, statement := range []string{
		`INSERT INTO projects (id, path, display_name, registered_at) VALUES ('one', '/one', 'One', '2026-01-02T03:04:05Z'), ('two', '/two', 'Two', 'x')`,
		`UPDATE projects SET display_name = 'nul' || char(0) || 'and é' WHERE id = 'one'`,
		`UPDATE projects SET display_name = CAST(x'ff00' AS TEXT) WHERE id = 'before'`,
		`UPDATE projects SET registered_at = 12.5 WHERE id = 'two'`,
		`INSERT INTO plugins (id, updated_at) VALUES ('p.one', 'x')`,
		`INSERT INTO plugin_values (plugin_id, key, value) VALUES ('p.one', 'a"b', '1'), ('p.one', 'gone', '2')`,
		`UPDATE plugin_values SET key = 'moved' WHERE key = 'a"b'`,
		`DELETE FROM plugin_values WHERE key = 'gone'`,
		`DELETE FROM projects WHERE id = 'two'`,
	} {
		if _, err := db.Exec(statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}
	stop()
	want := dumpDatabase(t, first)

	second := t.TempDir()
	runPrepare(t, second, opts)
	compareDumps(t, want, dumpDatabase(t, second))

	db, stop = openWatched(t, second, opts)
	if _, err := db.Exec(`DELETE FROM projects WHERE id = 'one'`); err != nil {
		t.Fatal(err)
	}
	stop()

	runPrepare(t, first, opts)
	compareDumps(t, dumpDatabase(t, second), dumpDatabase(t, first))
	if kept, _ := filepath.Glob(filepath.Join(first, "ao.db.before-postgres-*")); len(kept) == 0 {
		t.Fatal("the first disk's old ao.db was not kept")
	}
}

func TestPostgresGetsWritesMadeWhileItWasOff(t *testing.T) {
	opts := postgresOptions(t)
	dir := t.TempDir()
	store, _ := openWithPostgres(t, dir, opts)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	runOpen(t, dir)
	runSQL(t, dir, `INSERT INTO projects (id, path, display_name, registered_at) VALUES ('off', '/off', 'Off', 'x')`)
	store, _ = openWithPostgres(t, dir, opts)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	fresh := t.TempDir()
	runPrepare(t, fresh, opts)
	dump := dumpDatabase(t, fresh)
	compareDumps(t, dumpDatabase(t, dir), dump)
	if len(dump["projects"]) != 1 {
		t.Fatalf("projects = %q, want the one added while Postgres was off", dump["projects"])
	}
}

func TestPostgresHasOneOwner(t *testing.T) {
	opts := postgresOptions(t)
	opts.OwnerTimeout = 5 * time.Second
	store, mirror := openWithPostgres(t, t.TempDir(), opts)
	defer func() { _ = store.Close() }()
	if _, err := postgres.Prepare(context.Background(), t.TempDir(), opts); err == nil || !strings.Contains(err.Error(), "another PullCrew is using") {
		t.Fatalf("a second owner got %v", err)
	}
	conn, err := pgx.Connect(context.Background(), opts.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	if _, err := conn.Exec(context.Background(), "UPDATE "+opts.Schema+".pullcrew_meta SET owner = 'other'"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-mirror.Lost():
	case <-time.After(30 * time.Second):
		t.Fatal("the first owner did not notice that it lost the database")
	}
}

// openWatched is the store's writer alone, so a test can write values the store never writes.
func openWatched(t *testing.T, dir string, opts postgres.Options) (*sql.DB, func()) {
	t.Helper()
	ctx := context.Background()
	mirror, err := postgres.Prepare(ctx, dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := sql.Open("ao-sqlite", databaseURI(dir)+pragmas)
	if err != nil {
		t.Fatal(err)
	}
	watched, err := newWatchedDriver(ctx, plain, databaseURI(dir)+pragmas, mirror)
	if err != nil {
		t.Fatal(err)
	}
	if !watched.watching.Load() {
		t.Fatal("a migrated database is not watched from the first write")
	}
	db := sql.OpenDB(watched)
	db.SetMaxOpenConns(1)
	if err := watched.startMirror(ctx, db, db); err != nil {
		t.Fatal(err)
	}
	return db, func() {
		if err := errors.Join(mirror.Close(), db.Close()); err != nil {
			t.Fatal(err)
		}
	}
}

func runOpen(t *testing.T, dir string) {
	t.Helper()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func runPrepare(t *testing.T, dir string, opts postgres.Options) {
	t.Helper()
	mirror, err := postgres.Prepare(context.Background(), dir, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := mirror.Close(); err != nil {
		t.Fatal(err)
	}
}
