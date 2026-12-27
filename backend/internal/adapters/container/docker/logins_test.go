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
