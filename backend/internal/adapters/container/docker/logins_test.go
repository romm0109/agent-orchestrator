//go:build !windows

package docker

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func codexLogin(token, renewed string) string {
	return `{"tokens":{"access_token":"` + token + `"},"last_refresh":"` + renewed + `"}`
}

func TestSyncLoginKeepsTheNewestLogin(t *testing.T) {
	const (
		first  = "2026-01-01T00:00:00Z"
		second = "2026-01-02T00:00:00Z"
		third  = "2026-01-03T00:00:00Z"
	)
	engine := &Engine{opts: Options{DataDir: t.TempDir()}}
	home := t.TempDir()
	if err := os.MkdirAll(box.DockerState(engine.sessionRoot("app-1")), 0o700); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"CODEX_HOME": home}
	if err := engine.UseLogin("app-1", domain.HarnessCodex, env); err != nil {
		t.Fatal(err)
	}
	own, copied := filepath.Join(home, "auth.json"), filepath.Join(env["CODEX_HOME"], "auth.json")
	if own == copied {
		t.Fatal("the container would use the computer's own login")
	}
	for _, step := range []struct {
		name, file, content, want string
	}{
		{"first copy", own, codexLogin("a", first), codexLogin("a", first)},
		{"container renewed", copied, codexLogin("b", second), codexLogin("b", second)},
		{"computer renewed later", own, codexLogin("c", third), codexLogin("c", third)},
		{"computer went back to an older login", own, codexLogin("a", first), codexLogin("c", third)},
		{"computer signed out", own, `{"tokens":{}}`, codexLogin("c", third)},
		{"container's renewal was refused while the computer is signed out", copied, `{"tokens":{}}`, `{"tokens":{}}`},
		{"computer signed in again", own, codexLogin("a", first), codexLogin("a", first)},
	} {
		if err := os.WriteFile(step.file, []byte(step.content), 0o600); err != nil {
			t.Fatal(err)
		}
		before, err := os.ReadFile(own)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := engine.syncLogin(context.Background(), "app-1", domain.HarnessCodex); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		if got, _ := os.ReadFile(copied); string(got) != step.want {
			t.Errorf("%s: copy is %s, want %s", step.name, got, step.want)
		}
		if after, _ := os.ReadFile(own); string(after) != string(before) {
			t.Errorf("%s: the computer's own login changed", step.name)
		}
	}
	if info, err := os.Stat(copied); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("copy is readable by others: %v %v", info, err)
	}
}

func TestSyncHomeStaysInTheCopy(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	engine := &Engine{opts: Options{DataDir: t.TempDir()}}
	const login = ".local/share/kilo/auth.json"
	own := filepath.Join(home, login)
	write := func(file, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(own, "first login")
	write(filepath.Join(home, ".ssh", "id_ed25519"), "private")
	if err := os.MkdirAll(filepath.Join(home, ".config", "kilo"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".ssh"), filepath.Join(home, ".config", "kilo", "keys")); err != nil {
		t.Fatal(err)
	}
	if err := engine.writeLoginRecord("kilocode-default", loginRecord{}); err != nil {
		t.Fatal(err)
	}
	dir, _, err := engine.copyHome(context.Background(), "kilocode-default", recipes[domain.HarnessKilocode], false)
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(dir, login)
	if got, _ := os.ReadFile(copied); string(got) != "first login" {
		t.Fatalf("copy is %q", got)
	}
	if _, err := os.Stat(filepath.Join(dir, ".config", "kilo", "keys")); err == nil {
		t.Error("SSH keys were copied")
	}

	outside := t.TempDir()
	write(filepath.Join(outside, "auth.json"), "not the agent's")
	if err := os.RemoveAll(filepath.Dir(copied)); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Dir(copied)); err != nil {
		t.Fatal(err)
	}
	write(own, "a second login")
	if _, _, err := engine.copyHome(context.Background(), "kilocode-default", recipes[domain.HarnessKilocode], false); err == nil {
		t.Error("a link that a container made was followed")
	}
	if got, _ := os.ReadFile(filepath.Join(outside, "auth.json")); string(got) != "not the agent's" {
		t.Errorf("a file outside the copy became %q", got)
	}
}

func TestSyncHomeKeepsConversationsBesideTheLogin(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	engine := &Engine{opts: Options{DataDir: t.TempDir()}}
	kind := recipes[domain.HarnessOpenCodeV2]
	own := filepath.Join(home, kind.logins[0])
	if err := os.MkdirAll(filepath.Dir(own), 0o700); err != nil {
		t.Fatal(err)
	}
	run := func(file string, statements ...string) {
		t.Helper()
		db, err := openDatabase(file, "_pragma=journal_mode(wal)&")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		for _, statement := range statements {
			if _, err := db.Exec(statement); err != nil {
				t.Fatal(err)
			}
		}
	}
	tables := []string{"CREATE TABLE session (id TEXT PRIMARY KEY)"}
	for _, table := range kind.loginTables {
		tables = append(tables, "CREATE TABLE "+table+" (id TEXT PRIMARY KEY, value TEXT)")
	}
	run(own, append(tables, "INSERT INTO credential VALUES ('a', 'first')")...)
	if err := engine.writeLoginRecord("opencode-v2-default", loginRecord{}); err != nil {
		t.Fatal(err)
	}
	var copied string
	sync := func(want string) {
		t.Helper()
		dir, _, err := engine.copyHome(context.Background(), "opencode-v2-default", kind, false)
		if err != nil {
			t.Fatal(err)
		}
		copied = filepath.Join(dir, kind.logins[0])
		db, err := openDatabase(copied, "mode=ro&")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = db.Close() }()
		var got string
		if err := db.QueryRow("SELECT group_concat(value) || ' ' || (SELECT count(*) FROM session) FROM credential").Scan(&got); err != nil || got != want {
			t.Fatalf("copy has %q, %v; want %q", got, err, want)
		}
	}
	sync("first 0")
	run(copied, "INSERT INTO session VALUES ('the worker')")
	run(own, "INSERT INTO session VALUES ('the orchestrator')", "INSERT INTO session VALUES ('another')")
	sync("first 1")
	run(own, "UPDATE credential SET value = 'second'")
	sync("second 1")
}

func TestEveryAgentHasARecipe(t *testing.T) {
	for _, harness := range domain.AllHarnesses {
		if kind, ok := recipes[harness]; !ok || !kind.supported() && kind.why == "" {
			t.Errorf("%s: Docker mode can neither run it nor say why not", harness)
		}
	}
}
