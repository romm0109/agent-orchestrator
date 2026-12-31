package postgres

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	outboxTable = "postgres_outbox"
	stateTable  = "postgres_state"
	metaTable   = "pullcrew_meta"
	keyColumn   = "_pullcrew_key"
	exactColumn = "_pullcrew_exact"
)

// schema is one SQLite database's layout: enough to rebuild it and to know where its rows go.
type schema struct {
	UserVersion int64    `json:"userVersion"`
	Tables      []table  `json:"tables"`
	Virtual     []string `json:"virtual"`
	VirtualFTS  []string `json:"virtualFts"`
	After       []string `json:"after"`
}

type table struct {
	Name    string   `json:"name"`
	SQL     string   `json:"sql"`
	Columns []column `json:"columns"`
	// Key holds the primary key columns of a WITHOUT ROWID table. Other tables use the rowid.
	Key []string `json:"key,omitempty"`
}

type column struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

func quote(name string) string { return `"` + strings.ReplaceAll(name, `"`, `""`) + `"` }

func literal(text string) string { return "'" + strings.ReplaceAll(text, "'", "''") + "'" }

func ownTable(name string) bool { return name == outboxTable || name == stateTable }

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func readSchema(ctx context.Context, db querier) (schema, error) {
	var s schema
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&s.UserVersion); err != nil {
		return s, errors.Errorf("read database version: %w", err)
	}
	rows, err := db.QueryContext(ctx, `
SELECT m.type, m.name, m.sql, COALESCE(l.type, ''), COALESCE(l.wr, 0)
FROM sqlite_master m LEFT JOIN pragma_table_list l ON l.schema = 'main' AND l.name = m.name
WHERE m.sql IS NOT NULL AND m.name NOT LIKE 'sqlite\_%' ESCAPE '\' ORDER BY m.type = 'trigger', m.rowid`)
	if err != nil {
		return s, errors.Errorf("read tables: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var keyed []int
	for rows.Next() {
		var kind, name, text, listed string
		var withoutRowID bool
		if err := rows.Scan(&kind, &name, &text, &listed, &withoutRowID); err != nil {
			return s, err
		}
		switch {
		case ownTable(name) || listed == "shadow":
		case listed == "virtual":
			s.Virtual = append(s.Virtual, text)
			if strings.Contains(strings.ToLower(text), "using fts5") {
				s.VirtualFTS = append(s.VirtualFTS, name)
			}
		case kind == "table":
			if withoutRowID {
				keyed = append(keyed, len(s.Tables))
			}
			s.Tables = append(s.Tables, table{Name: name, SQL: text})
		default:
			s.After = append(s.After, text)
		}
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	for i := range s.Tables {
		if err := readColumns(ctx, db, &s.Tables[i]); err != nil {
			return s, err
		}
	}
	for i := range s.Tables {
		keep := false
		for _, k := range keyed {
			keep = keep || k == i
		}
		if !keep {
			s.Tables[i].Key = nil
		}
	}
	return s, nil
}

func readColumns(ctx context.Context, db querier, t *table) error {
	rows, err := db.QueryContext(ctx, `SELECT name, type, pk FROM pragma_table_xinfo(?) WHERE hidden = 0 ORDER BY cid`, t.Name)
	if err != nil {
		return errors.Errorf("read columns of %s: %w", t.Name, err)
	}
	defer func() { _ = rows.Close() }()
	keys := map[int]string{}
	for rows.Next() {
		var name, declared string
		var pk int
		if err := rows.Scan(&name, &declared, &pk); err != nil {
			return err
		}
		t.Columns = append(t.Columns, column{Name: name, Kind: postgresType(declared)})
		if pk > 0 {
			keys[pk] = name
		}
	}
	for i := 1; i <= len(keys); i++ {
		t.Key = append(t.Key, keys[i])
	}
	return rows.Err()
}

func postgresType(declared string) string {
	declared = strings.ToUpper(declared)
	has := func(parts ...string) bool {
		for _, part := range parts {
			if strings.Contains(declared, part) {
				return true
			}
		}
		return false
	}
	switch {
	case has("INT", "BOOL"):
		return "bigint"
	case has("CHAR", "CLOB", "TEXT", "DATE", "TIME"):
		return "text"
	case has("BLOB"):
		return "bytea"
	case has("REAL", "FLOA", "DOUBLE"):
		return "double precision"
	default:
		return "text"
	}
}

func (t table) createSQL(into string) string {
	keyType := "bigint"
	if t.Key != nil {
		keyType = "text"
	}
	lines := make([]string, 0, len(t.Columns)+2)
	lines = append(lines, quote(keyColumn)+" "+keyType+" PRIMARY KEY")
	for _, c := range t.Columns {
		lines = append(lines, quote(c.Name)+" "+c.Kind)
	}
	lines = append(lines, quote(exactColumn)+" text")
	return fmt.Sprintf("CREATE TABLE %s.%s (%s)", quote(into), quote(t.Name), strings.Join(lines, ", "))
}

func (t table) columnNames() []string {
	names := []string{keyColumn}
	for _, c := range t.Columns {
		names = append(names, c.Name)
	}
	return append(names, exactColumn)
}

// keySQL names a row in SQLite. row is "", "OLD." or "NEW.".
func (t table) keySQL(row string) string {
	if t.Key == nil {
		return row + "rowid"
	}
	parts := make([]string, len(t.Key))
	for i, name := range t.Key {
		parts[i] = row + quote(name)
	}
	return "json_array(" + strings.Join(parts, ", ") + ")"
}

// selectSQL reads rows as stored. The unary plus drops the declared type, so the driver does not turn text into times.
func (t table) selectSQL() string {
	parts := make([]string, 0, len(t.Columns)+1)
	parts = append(parts, t.keySQL(""))
	for _, c := range t.Columns {
		parts = append(parts, "+"+quote(c.Name))
	}
	return "SELECT " + strings.Join(parts, ", ") + " FROM " + quote(t.Name)
}

func (t table) triggers() []string {
	record := func(row string) string {
		return fmt.Sprintf("INSERT INTO %s (tbl, row_key) VALUES (%s, %s);", outboxTable, literal(t.Name), t.keySQL(row))
	}
	name := func(event string) string { return quote("postgres_" + t.Name + "_" + event) }
	return []string{
		fmt.Sprintf("CREATE TEMP TRIGGER IF NOT EXISTS %s AFTER INSERT ON main.%s BEGIN %s END", name("insert"), quote(t.Name), record("NEW.")),
		fmt.Sprintf("CREATE TEMP TRIGGER IF NOT EXISTS %s AFTER DELETE ON main.%s BEGIN %s END", name("delete"), quote(t.Name), record("OLD.")),
		fmt.Sprintf("CREATE TEMP TRIGGER IF NOT EXISTS %s AFTER UPDATE ON main.%s WHEN %s IS %s BEGIN %s END", name("update"), quote(t.Name), t.keySQL("OLD."), t.keySQL("NEW."), record("NEW.")),
		fmt.Sprintf("CREATE TEMP TRIGGER IF NOT EXISTS %s AFTER UPDATE ON main.%s WHEN %s IS NOT %s BEGIN %s %s END", name("rekey"), quote(t.Name), t.keySQL("OLD."), t.keySQL("NEW."), record("OLD."), record("NEW.")),
	}
}

type exactValue struct {
	Type  string `json:"t"`
	Value string `json:"v"`
}

// scanRow reads one row of selectSQL and returns it in columnNames order. SQLite lets any column hold any
// type; a value its Postgres column cannot hold goes to the exact column instead.
func (t table) scanRow(rows *sql.Rows) ([]any, error) {
	values := make([]any, len(t.Columns)+2)
	into := make([]any, len(t.Columns)+1)
	for i := range into {
		into[i] = &values[i]
	}
	if err := rows.Scan(into...); err != nil {
		return nil, errors.Errorf("read a row of %s: %w", t.Name, err)
	}
	exact := map[string]exactValue{}
	for i, c := range t.Columns {
		value := values[i+1]
		if value == nil || fits(value, c.Kind) {
			continue
		}
		switch v := value.(type) {
		case int64:
			exact[c.Name] = exactValue{"i", strconv.FormatInt(v, 10)}
		case float64:
			exact[c.Name] = exactValue{"r", strconv.FormatFloat(v, 'g', -1, 64)}
		case string:
			exact[c.Name] = exactValue{"s", base64.StdEncoding.EncodeToString([]byte(v))}
		case []byte:
			exact[c.Name] = exactValue{"b", base64.StdEncoding.EncodeToString(v)}
		default:
			return nil, errors.Errorf("%s.%s holds a value of unknown type %T", t.Name, c.Name, value)
		}
		values[i+1] = nil
	}
	if len(exact) == 0 {
		return values, nil
	}
	text, err := json.Marshal(exact)
	values[len(values)-1] = string(text)
	return values, err
}

func fits(value any, kind string) bool {
	switch v := value.(type) {
	case int64:
		return kind == "bigint"
	case float64:
		return kind == "double precision"
	case []byte:
		return kind == "bytea"
	case string:
		return kind == "text" && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
	}
	return false
}

// restoreExact undoes scanRow: values are in columnNames order, the result starts with the key.
func (t table) restoreExact(values []any) ([]any, error) {
	last := len(values) - 1
	text, _ := values[last].(string)
	values = values[:last]
	if text == "" {
		return values, nil
	}
	var exact map[string]exactValue
	if err := json.Unmarshal([]byte(text), &exact); err != nil {
		return nil, errors.Errorf("read exact values of %s: %w", t.Name, err)
	}
	for i, c := range t.Columns {
		value, ok := exact[c.Name]
		if !ok {
			continue
		}
		var err error
		switch value.Type {
		case "i":
			values[i+1], err = strconv.ParseInt(value.Value, 10, 64)
		case "r":
			values[i+1], err = strconv.ParseFloat(value.Value, 64)
		default:
			var raw []byte
			raw, err = base64.StdEncoding.DecodeString(value.Value)
			values[i+1] = raw
			if value.Type == "s" {
				values[i+1] = string(raw)
			}
		}
		if err != nil {
			return nil, errors.Errorf("read exact value of %s.%s: %w", t.Name, c.Name, err)
		}
	}
	return values, nil
}
