package postgres

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func (m *Mirror) snapshot(ctx context.Context) (*sql.Tx, error) {
	tx, err := m.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, errors.Errorf("read ao.db: %w", err)
	}
	return tx, nil
}

func (m *Mirror) copyAll(ctx context.Context, s schema, text string) error {
	local, err := m.snapshot(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = local.Rollback() }()
	last, sequences, err := readSequences(ctx, local)
	if err != nil {
		return err
	}
	if err := m.connect(ctx); err != nil {
		return err
	}
	remote, err := m.conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = remote.Rollback(ctx) }()
	old, err := remote.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = $1 AND tablename <> $2`, m.opts.Schema, metaTable)
	if err != nil {
		return err
	}
	names, err := pgx.CollectRows(old, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, name := range names {
		if _, err := remote.Exec(ctx, "DROP TABLE "+pgx.Identifier{m.opts.Schema, name}.Sanitize()); err != nil {
			return err
		}
	}
	for _, t := range s.Tables {
		if _, err := remote.Exec(ctx, t.createSQL(m.opts.Schema)); err != nil {
			return errors.Errorf("create %s: %w", t.Name, err)
		}
		if err := m.copyRows(ctx, local, remote, t, t.selectSQL()); err != nil {
			return err
		}
	}
	if err := m.saveMeta(ctx, remote, last, sequences, &text); err != nil {
		return err
	}
	if err := remote.Commit(ctx); err != nil {
		return err
	}
	m.stored = text
	_ = local.Rollback()
	return m.clearOutbox(ctx, last)
}

func (m *Mirror) copyRows(ctx context.Context, local *sql.Tx, remote pgx.Tx, t table, query string, args ...any) error {
	rows, err := local.QueryContext(ctx, query, args...)
	if err != nil {
		return errors.Errorf("read %s: %w", t.Name, err)
	}
	defer func() { _ = rows.Close() }()
	if _, err := remote.CopyFrom(ctx, pgx.Identifier{m.opts.Schema, t.Name}, t.columnNames(), pgx.CopyFromFunc(func() ([]any, error) {
		if !rows.Next() {
			return nil, rows.Err()
		}
		return t.scanRow(rows)
	})); err != nil {
		return errors.Errorf("copy %s: %w", t.Name, err)
	}
	return nil
}

func readSequences(ctx context.Context, tx *sql.Tx) (int64, string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT name, seq FROM sqlite_sequence`)
	if err != nil {
		return 0, "", errors.Errorf("read ao.db's counters: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var last int64
	sequences := map[string]int64{}
	for rows.Next() {
		var name string
		var seq int64
		if err := rows.Scan(&name, &seq); err != nil {
			return 0, "", err
		}
		if name == outboxTable {
			last = seq
		} else {
			sequences[name] = seq
		}
	}
	if err := rows.Err(); err != nil {
		return 0, "", err
	}
	text, err := json.Marshal(sequences)
	return last, string(text), err
}

func (m *Mirror) saveMeta(ctx context.Context, tx pgx.Tx, position int64, sequences string, text *string) error {
	tag, err := tx.Exec(ctx, "UPDATE "+m.metaName()+" SET position = $1, sequences = $2, sqlite_schema = COALESCE($3, sqlite_schema), seen_at = now(), changed_at = now() WHERE owner = $4", position, sequences, text, m.owner)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTakenOver
	}
	return nil
}

// copyChanges copies the outbox, one Postgres transaction for each batch. A batch is sent again if this
// process dies before it clears the outbox, which changes nothing in Postgres.
func (m *Mirror) copyChanges(ctx context.Context) error {
	for {
		more, err := m.copyBatch(ctx)
		if err != nil || !more {
			return err
		}
	}
}

func (m *Mirror) copyBatch(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, copyTimeout)
	defer cancel()
	local, err := m.snapshot(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = local.Rollback() }()
	last, count, changed, err := readOutbox(ctx, local)
	if err != nil || count == 0 {
		return false, err
	}
	_, sequences, err := readSequences(ctx, local)
	if err != nil {
		return false, err
	}
	if err := m.connect(ctx); err != nil {
		return false, err
	}
	remote, err := m.conn.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = remote.Rollback(ctx) }()
	for _, name := range slices.Sorted(maps.Keys(changed)) {
		if err := m.copyKeys(ctx, local, remote, name, changed[name]); err != nil {
			return false, err
		}
	}
	if err := m.saveMeta(ctx, remote, last, sequences, nil); err != nil {
		return false, err
	}
	if err := remote.Commit(ctx); err != nil {
		return false, err
	}
	_ = local.Rollback()
	return count == batchRows, m.clearOutbox(ctx, last)
}

func readOutbox(ctx context.Context, tx *sql.Tx) (last int64, count int, changed map[string]map[any]struct{}, err error) {
	rows, err := tx.QueryContext(ctx, "SELECT id, tbl, row_key FROM "+outboxTable+" ORDER BY id LIMIT ?", batchRows)
	if err != nil {
		return 0, 0, nil, errors.Errorf("read the Postgres outbox: %w", err)
	}
	defer func() { _ = rows.Close() }()
	changed = map[string]map[any]struct{}{}
	for rows.Next() {
		var name string
		var key any
		if err := rows.Scan(&last, &name, &key); err != nil {
			return 0, 0, nil, err
		}
		if changed[name] == nil {
			changed[name] = map[any]struct{}{}
		}
		changed[name][key] = struct{}{}
		count++
	}
	return last, count, changed, rows.Err()
}

func (m *Mirror) copyKeys(ctx context.Context, local *sql.Tx, remote pgx.Tx, name string, keys map[any]struct{}) error {
	t, ok := m.tables[name]
	if !ok {
		return errors.Errorf("the Postgres outbox names an unknown table %q", name)
	}
	list := slices.Collect(maps.Keys(keys))
	var all any
	if t.Key == nil {
		ids := make([]int64, len(list))
		for i, key := range list {
			ids[i], _ = key.(int64)
		}
		all = ids
	} else {
		texts := make([]string, len(list))
		for i, key := range list {
			texts[i], _ = key.(string)
		}
		all = texts
	}
	text, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if _, err := remote.Exec(ctx, "DELETE FROM "+pgx.Identifier{m.opts.Schema, name}.Sanitize()+" WHERE "+quote(keyColumn)+" = ANY($1)", all); err != nil {
		return errors.Errorf("replace rows of %s: %w", name, err)
	}
	return m.copyRows(ctx, local, remote, t, t.selectSQL()+" WHERE "+t.keySQL("")+" IN (SELECT value FROM json_each(?))", string(text))
}

func (m *Mirror) clearOutbox(ctx context.Context, last int64) error {
	if _, err := m.writer.ExecContext(ctx, "DELETE FROM "+outboxTable+" WHERE id <= ?", last); err != nil {
		return errors.Errorf("clear the Postgres outbox: %w", err)
	}
	return nil
}

// restore builds ao.db from Postgres beside the old file and then swaps them. The old file is kept.
func (m *Mirror) restore(ctx context.Context, from meta, replace bool) error {
	m.opts.Log.Info("postgres: building ao.db from the copy in Postgres")
	var s schema
	if err := json.Unmarshal([]byte(from.schema), &s); err != nil {
		return errors.Errorf("read the schema saved in Postgres: %w", err)
	}
	building := m.dbPath + ".restoring"
	if err := removeDatabase(building); err != nil {
		return err
	}
	epoch := token()
	if err := m.build(ctx, building, s, from.position, epoch); err != nil {
		return errors.Join(errors.Errorf("build ao.db from Postgres: %w", err), removeDatabase(building))
	}
	tag, err := m.conn.Exec(ctx, "UPDATE "+m.metaName()+" SET epoch = $1, seen_at = now() WHERE owner = $2", epoch, m.owner)
	if err != nil {
		return errors.Errorf("save the new state in Postgres: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrTakenOver
	}
	m.epoch = epoch
	if replace {
		aside := asidePath(m.dbPath)
		m.opts.Log.Warn("postgres: this disk's ao.db is not the one in Postgres; keeping it under another name", "path", aside)
		for _, suffix := range []string{"-wal", "-shm", ""} {
			if err := os.Rename(m.dbPath+suffix, aside+suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
				return errors.Errorf("move the old ao.db aside: %w", err)
			}
		}
	}
	if err := os.Rename(building, m.dbPath); err != nil {
		return errors.Errorf("put the new ao.db in place: %w", err)
	}
	return nil
}

func removeDatabase(path string) error {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func (m *Mirror) build(ctx context.Context, path string, s schema, position int64, epoch string) (err error) {
	db, err := openFile(path, "?_pragma=auto_vacuum(INCREMENTAL)&_pragma=foreign_keys(OFF)")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, db.Close()) }()
	remote, err := m.conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return err
	}
	defer func() { _ = remote.Rollback(ctx) }()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, t := range s.Tables {
		if _, err := tx.ExecContext(ctx, t.SQL); err != nil {
			return errors.Errorf("create %s: %w", t.Name, err)
		}
		if err := m.fill(ctx, remote, tx, t); err != nil {
			return err
		}
	}
	for _, statement := range append(slices.Clone(s.Virtual), s.After...) {
		if _, err := tx.ExecContext(ctx, statement); err != nil {
			return errors.Errorf("run %q: %w", firstLine(statement), err)
		}
	}
	for _, name := range s.VirtualFTS {
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES ('rebuild')", quote(name), quote(name))); err != nil {
			return errors.Errorf("rebuild %s: %w", name, err)
		}
	}
	if _, err := tx.ExecContext(ctx, "CREATE TABLE "+outboxTable+" (id INTEGER PRIMARY KEY AUTOINCREMENT, tbl TEXT NOT NULL, row_key NOT NULL)"); err != nil {
		return err
	}
	if err := m.fillSequences(ctx, remote, tx, position); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", s.UserVersion)); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return saveLocalState(ctx, db, epoch, m.owner)
}

func (m *Mirror) fill(ctx context.Context, remote pgx.Tx, tx *sql.Tx, t table) error {
	names := t.columnNames()
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = quote(name)
	}
	rows, err := remote.Query(ctx, "SELECT "+strings.Join(quoted, ", ")+" FROM "+pgx.Identifier{m.opts.Schema, t.Name}.Sanitize()+" ORDER BY "+quote(keyColumn))
	if err != nil {
		return errors.Errorf("read %s: %w", t.Name, err)
	}
	defer rows.Close()
	into := append([]string{"rowid"}, quoted[1:len(quoted)-1]...)
	if t.Key != nil {
		into = into[1:]
	}
	insert, err := tx.PrepareContext(ctx, fmt.Sprintf("INSERT INTO %s (%s) VALUES (?%s)", quote(t.Name), strings.Join(into, ", "), strings.Repeat(", ?", len(into)-1)))
	if err != nil {
		return errors.Errorf("prepare %s: %w", t.Name, err)
	}
	defer func() { _ = insert.Close() }()
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			return errors.Errorf("read a row of %s: %w", t.Name, err)
		}
		if values, err = t.restoreExact(values); err != nil {
			return err
		}
		if t.Key != nil {
			values = values[1:]
		}
		if _, err := insert.ExecContext(ctx, values...); err != nil {
			return errors.Errorf("write a row of %s: %w", t.Name, err)
		}
	}
	return rows.Err()
}

func (m *Mirror) fillSequences(ctx context.Context, remote pgx.Tx, tx *sql.Tx, position int64) error {
	var text string
	if err := remote.QueryRow(ctx, "SELECT sequences FROM "+m.metaName()).Scan(&text); err != nil {
		return err
	}
	sequences := map[string]int64{}
	if err := json.Unmarshal([]byte(text), &sequences); err != nil {
		return errors.Errorf("read the counters saved in Postgres: %w", err)
	}
	sequences[outboxTable] = position
	if _, err := tx.ExecContext(ctx, `DELETE FROM sqlite_sequence`); err != nil {
		return err
	}
	for name, seq := range sequences {
		if _, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) VALUES (?, ?)`, name, seq); err != nil {
			return err
		}
	}
	return nil
}

func firstLine(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	return line
}
