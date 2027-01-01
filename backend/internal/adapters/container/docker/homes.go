package docker

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	_ "modernc.org/sqlite" // Reads the logins that agents keep in SQLite.

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	dataPrefix = "data:"
	// The copy of Orchestrator's own folders for an agent, inside its home.
	copiedData = ".orchestrator-data"

	maxCopiedFile = 64 << 20
	maxCopyDepth  = 12
)

// Old conversations, caches and programs of this computer stay here.
var notCopied = []string{
	"sessions", "session", "conversations", "transcripts", "chats", "projects", "history", "logs", "log", "cache", ".cache",
	"tmp", "node_modules", ".git", "bin", "versions", "runtime", "crashes", "updates", "backups", "computer", "worktrees",
}

func copiedPath(rel string) string {
	if own, ok := strings.CutPrefix(rel, dataPrefix); ok {
		return path.Join(copiedData, own)
	}
	return rel
}

// sourcePath is where this computer keeps rel.
func (e *Engine) sourcePath(kind recipe, homes map[string]string, rel string) (string, error) {
	if own, ok := strings.CutPrefix(rel, dataPrefix); ok {
		return filepath.Join(e.opts.DataDir, own), nil
	}
	for variable, folder := range kind.homes {
		if rest, ok := within(rel, folder); ok && homes[variable] != "" {
			return filepath.Join(homes[variable], rest), nil
		}
	}
	for variable, folder := range map[string]string{"XDG_CONFIG_HOME": ".config", "XDG_DATA_HOME": ".local/share"} {
		if rest, ok := within(rel, folder); ok && filepath.IsAbs(os.Getenv(variable)) {
			return filepath.Join(os.Getenv(variable), rest), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.Errorf("find the home folder: %w", err)
	}
	if e.goos() == "darwin" && kind.macLogins[rel] != "" {
		return filepath.Join(home, kind.macLogins[rel]), nil
	}
	return filepath.Join(home, rel), nil
}

func within(rel, folder string) (string, bool) {
	if rel == folder {
		return "", true
	}
	return strings.CutPrefix(rel, folder+"/")
}

type homeCopy struct {
	target *os.Root
	record *loginRecord
	kind   recipe
	seen   map[string]bool
	texts  map[string]string
	edit   func(rel string, data []byte) []byte
}

// syncHome copies what changed on this computer since the last copy. The copy is
// writable in containers, so it is only written through an os.Root.
func (e *Engine) syncHome(ctx context.Context, kind recipe, record *loginRecord, dir string, interactive bool) (map[string]string, error) {
	target, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.Errorf("open the agent's copied home: %w", err)
	}
	defer func() { _ = target.Close() }()
	if record.Files == nil {
		record.Files = map[string]string{}
	}
	c := &homeCopy{target: target, record: record, kind: kind, seen: map[string]bool{}, texts: map[string]string{}}
	for _, rel := range slices.Concat(kind.logins, kind.settings) {
		source, err := e.sourcePath(kind, record.Homes, rel)
		if err != nil {
			return nil, err
		}
		if err := c.add(ctx, source, copiedPath(rel), 0); err != nil {
			return nil, err
		}
	}
	c.removeGone()
	if e.goos() == "darwin" {
		for _, item := range kind.keychain {
			if err := c.addKeychain(ctx, item, interactive); err != nil {
				return nil, err
			}
		}
	}
	return c.texts, nil
}

func (c *homeCopy) isLogin(rel string) bool {
	return slices.ContainsFunc(c.kind.logins, func(login string) bool {
		_, ok := within(rel, copiedPath(login))
		return ok
	})
}

func (c *homeCopy) add(ctx context.Context, source, rel string, depth int) error {
	if c.seen[rel] || depth > maxCopyDepth || ctx.Err() != nil {
		return ctx.Err()
	}
	resolved, err := filepath.EvalSymlinks(source)
	if err != nil || strings.Contains(resolved+"/", "/.ssh/") {
		return nil //nolint:nilerr // The agent does not have this file.
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil //nolint:nilerr // The agent does not have this file.
	}
	if info.IsDir() {
		entries, err := os.ReadDir(resolved)
		if err != nil {
			return errors.Errorf("read %s: %w", source, err)
		}
		for _, entry := range entries {
			_, plugin := within(rel, "plugins")
			if slices.Contains(notCopied, entry.Name()) && !plugin || strings.HasSuffix(entry.Name(), ".lock") {
				continue
			}
			if err := c.add(ctx, filepath.Join(resolved, entry.Name()), path.Join(rel, entry.Name()), depth+1); err != nil {
				return err
			}
		}
		return nil
	}
	if !info.Mode().IsRegular() || info.Size() > maxCopiedFile {
		return nil
	}
	c.seen[rel] = true
	return c.addFile(ctx, resolved, rel, info)
}

func (c *homeCopy) addFile(ctx context.Context, source, rel string, info fs.FileInfo) error {
	database := slices.Contains([]string{".db", ".sqlite", ".sqlite3"}, path.Ext(rel))
	stamp := fmt.Sprintf("%d %d", info.Size(), info.ModTime().UnixNano())
	if database {
		if wal, err := os.Stat(source + "-wal"); err == nil {
			stamp += fmt.Sprintf(" %d %d", wal.Size(), wal.ModTime().UnixNano())
			if wal.ModTime().After(info.ModTime()) {
				info = wal
			}
		}
	}
	login := c.isLogin(rel)
	shared := database && login && len(c.kind.loginTables) > 0
	if shared {
		var err error
		if stamp, err = loginDigest(ctx, source, c.kind.loginTables); err != nil {
			return errors.Errorf("read %s: %w", source, err)
		}
	}
	copied, err := c.target.Lstat(rel)
	if err == nil && c.record.Files[rel] == stamp {
		return c.keepText(source, rel, info.Size())
	}
	// A container may have renewed the login since this computer did.
	if err == nil && login && !shared && c.record.Files[rel] != "" && !info.ModTime().After(copied.ModTime()) {
		return nil
	}
	var data []byte
	if err == nil && shared {
		data, _ = c.mergeLogin(ctx, source, rel)
	}
	if len(data) > 0 {
		err = nil
	} else if database {
		data, err = readDatabase(ctx, source)
	} else {
		data, err = os.ReadFile(source)
	}
	if err != nil {
		return errors.Errorf("read %s: %w", source, err)
	}
	// Agents empty a login file when they sign out or a renewal is refused.
	if login && (len(strings.TrimSpace(string(data))) < 3 || c.kind.pointer != "" && strings.Contains(string(data), c.kind.pointer)) {
		return nil
	}
	if c.edit != nil {
		data = c.edit(rel, data)
	}
	mode := fs.FileMode(0o600)
	if info.Mode()&0o100 != 0 {
		mode = 0o700
	}
	if err := writeInside(c.target, rel, data, mode); err != nil {
		return err
	}
	if database {
		for _, journal := range []string{"-wal", "-shm"} {
			_ = c.target.Remove(rel + journal)
		}
	}
	c.record.Files[rel] = stamp
	return c.keepText(source, rel, info.Size())
}

// Settings are kept to look for programs that only this computer has.
func (c *homeCopy) keepText(source, rel string, size int64) error {
	if c.isLogin(rel) || size > 1<<20 || !slices.Contains([]string{".json", ".jsonc", ".toml", ".yaml", ".yml"}, path.Ext(rel)) {
		return nil
	}
	data, err := os.ReadFile(source)
	if err != nil {
		return errors.Errorf("read %s: %w", source, err)
	}
	c.texts[rel] = string(data)
	return nil
}

func writeInside(root *os.Root, rel string, data []byte, mode fs.FileMode) error {
	if err := root.MkdirAll(path.Dir(rel), 0o700); err != nil {
		return errors.Errorf("copy %s: %w", rel, err)
	}
	next := rel + ".ao-new"
	if err := root.RemoveAll(next); err != nil {
		return errors.Errorf("copy %s: %w", rel, err)
	}
	file, err := root.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return errors.Errorf("copy %s: %w", rel, err)
	}
	_, err = file.Write(data)
	if err := errors.Join(err, file.Close()); err != nil {
		return errors.Errorf("copy %s: %w", rel, err)
	}
	if err := root.Rename(next, rel); err != nil {
		return errors.Errorf("copy %s: %w", rel, err)
	}
	return nil
}

// An agent may have the database open, so its file alone can miss the last changes.
func readDatabase(ctx context.Context, source string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "ao-login-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	db, err := openDatabase(source, "mode=ro&")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	target := filepath.Join(dir, "copy")
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", target); err != nil {
		return nil, err
	}
	return os.ReadFile(target)
}

func openDatabase(file, query string) (*sql.DB, error) {
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Opaque: (&url.URL{Path: file}).EscapedPath(), RawQuery: query + "_pragma=busy_timeout(5000)"}).String())
}

func loginDigest(ctx context.Context, source string, tables []string) (string, error) {
	db, err := openDatabase(source, "mode=ro&")
	if err != nil {
		return "", err
	}
	defer func() { _ = db.Close() }()
	var parts []string
	for _, table := range tables {
		rows, err := tableRows(ctx, db, table)
		if err != nil {
			return "", err
		}
		parts = append(parts, table, rows)
	}
	return "login " + digest(parts...), nil
}

func tableRows(ctx context.Context, db *sql.DB, table string) (string, error) {
	var found int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", table).Scan(&found); err != nil || found == 0 {
		return "", err
	}
	rows, err := db.QueryContext(ctx, "SELECT * FROM "+table+" ORDER BY 1") //nolint:gosec // The tables are named in recipes.
	if err != nil {
		return "", err
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		return "", err
	}
	values, targets := make([]any, len(columns)), make([]any, len(columns))
	for i := range values {
		targets[i] = &values[i]
	}
	var text strings.Builder
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return "", err
		}
		fmt.Fprintf(&text, "%q\n", values)
	}
	return text.String(), rows.Err()
}

// mergeLogin returns the copied database with this computer's login and the
// conversations that containers wrote.
func (c *homeCopy) mergeLogin(ctx context.Context, source, rel string) ([]byte, error) {
	dir, err := os.MkdirTemp("", "ao-login-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	own := filepath.Join(dir, "own")
	for _, suffix := range []string{"", "-wal"} {
		data, err := c.target.ReadFile(rel + suffix)
		if errors.Is(err, fs.ErrNotExist) && suffix != "" {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(own+suffix, data, 0o600); err != nil {
			return nil, err
		}
	}
	login, err := readDatabase(ctx, source)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "login"), login, 0o600); err != nil {
		return nil, err
	}
	db, err := openDatabase(own, "")
	if err != nil {
		return nil, err
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	statements := []string{"ATTACH '" + filepath.Join(dir, "login") + "' AS login"}
	for _, table := range c.kind.loginTables {
		statements = append(statements, "DELETE FROM main."+table, "INSERT INTO main."+table+" SELECT * FROM login."+table)
	}
	for _, statement := range statements {
		if _, err := db.ExecContext(ctx, statement); err != nil {
			return nil, err
		}
	}
	return readDatabase(ctx, own)
}

// useHome points a session at the shared copy of its agent's settings and login.
func (e *Engine) useHome(session domain.SessionID, harness domain.AgentHarness, env map[string]string) error {
	kind, ok := recipes[harness]
	if !ok {
		return errors.Errorf("%s has no login that Docker mode can copy", harness)
	}
	name, homes := e.homeName(harness, kind, env)
	for variable := range homes {
		delete(env, variable)
	}
	e.loginsMu.Lock()
	defer e.loginsMu.Unlock()
	record, _ := e.readLoginRecord(name)
	record.Homes = homes
	if err := e.writeLoginRecord(name, record); err != nil {
		return err
	}
	if err := writePrivate(e.sessionLoginFile(string(session)), []byte(name)); err != nil {
		return err
	}
	env["AO_RUN_FILE"] = runFile(e.sessionRoot(string(session)))
	return nil
}

func (e *Engine) homeName(harness domain.AgentHarness, kind recipe, env map[string]string) (string, map[string]string) {
	homes := map[string]string{}
	var custom []string
	for _, variable := range slices.Sorted(maps.Keys(kind.homes)) {
		value := strings.TrimSpace(env[variable])
		if value == "" {
			value = strings.TrimSpace(os.Getenv(variable))
		}
		if !filepath.IsAbs(value) {
			continue
		}
		if _, own := within(filepath.ToSlash(value), filepath.ToSlash(e.opts.DataDir)); own {
			continue
		}
		homes[variable] = value
		custom = append(custom, variable, value)
	}
	if len(homes) == 0 {
		return string(harness) + "-default", nil
	}
	return string(harness) + "-" + digest(custom...), homes
}

// copyHome is called with loginsMu held.
func (e *Engine) copyHome(ctx context.Context, name string, kind recipe, interactive bool) (string, map[string]string, error) {
	record, err := e.readLoginRecord(name)
	if err != nil {
		return "", nil, errors.Errorf("read the agent's login: %w", err)
	}
	dir := filepath.Join(e.loginsDir(), name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, errors.Errorf("create the login copy: %w", err)
	}
	texts, err := e.syncHome(ctx, kind, &record, dir, interactive)
	if err != nil {
		return "", nil, err
	}
	return dir, texts, e.writeLoginRecord(name, record)
}

// syncOwnFolder copies the settings of an agent that keeps everything in one folder.
func (e *Engine) syncOwnFolder(kind login, record *loginRecord, dir string) (map[string]string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, errors.Errorf("create the login copy: %w", err)
	}
	target, err := os.OpenRoot(dir)
	if err != nil {
		return nil, errors.Errorf("open the login copy: %w", err)
	}
	defer func() { _ = target.Close() }()
	if record.Files == nil {
		record.Files = map[string]string{}
	}
	c := &homeCopy{target: target, record: record, seen: map[string]bool{}, texts: map[string]string{}, edit: kind.edit}
	for _, rel := range kind.settings {
		if err := c.add(context.Background(), filepath.Join(record.Home, rel), rel, 0); err != nil {
			return nil, err
		}
	}
	c.removeGone()
	return c.texts, nil
}

func (c *homeCopy) removeGone() {
	for rel := range c.record.Files {
		if !c.seen[rel] && !strings.HasPrefix(rel, keychainRecord) && !c.isLogin(rel) {
			_ = c.target.Remove(rel)
			delete(c.record.Files, rel)
		}
	}
}
