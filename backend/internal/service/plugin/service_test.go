package plugin

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

func startService(t *testing.T) *Service {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	store, err := sqlitetest.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	s := New(Deps{
		Store: store, Dir: t.TempDir(), RunDir: t.TempDir(), AppVersion: "1.0.0",
		Node:   func(context.Context) (string, error) { return node, nil },
		Notify: func(context.Context, ports.NotificationIntent) error { return nil },
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func writePlugin(t *testing.T, s *Service, id, code string) {
	t.Helper()
	dir := filepath.Join(s.deps.Dir, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"` + id + `","name":"Test","version":"1.0.0","api":1,"main":"index.mjs","uses":{"events":["worker.started"]}}`
	for name, text := range map[string]string{"plugin.json": manifest, "index.mjs": code} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func turnOn(t *testing.T, s *Service, id domain.PluginID) {
	t.Helper()
	plugin, err := s.Get(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.TurnOn(t.Context(), id, Approval{Hash: plugin.Hash, AllProjects: true}); err != nil {
		t.Fatal(err)
	}
}

func waitForState(t *testing.T, s *Service, id domain.PluginID, want State) {
	t.Helper()
	var plugin Plugin
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		if plugin, err = s.Get(t.Context(), id); err != nil {
			t.Fatal(err)
		}
		if plugin.State == want {
			return
		}
	}
	t.Fatalf("%s is %s (%s), want %s", id, plugin.State, plugin.Reason, want)
}

func waitForLog(t *testing.T, s *Service, id domain.PluginID, want string) {
	t.Helper()
	var log string
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		log, _ = s.Logs(t.Context(), id, 100)
		if strings.Contains(log, want) {
			return
		}
	}
	t.Fatalf("log of %s has no %q:\n%s", id, want, log)
}

func TestChangedCodeRunsOnlyAfterApproval(t *testing.T) {
	s := startService(t)
	writePlugin(t, s, "me.news", `export default (ao) => ao.log("first code")`)
	turnOn(t, s, "me.news")
	waitForLog(t, s, "me.news", "first code")
	seen, err := s.Get(t.Context(), "me.news")
	if err != nil {
		t.Fatal(err)
	}

	writePlugin(t, s, "me.news", `export default (ao) => ao.log("second code")`)
	waitForState(t, s, "me.news", StateChanged)
	if _, err := s.Reload(t.Context(), "me.news"); err != nil {
		t.Fatal(err)
	}
	if err := s.Call(t.Context(), "me.news", "ping", nil, nil); err == nil {
		t.Fatal("the plugin still runs while its new code waits for approval")
	}
	if _, err := s.TurnOn(t.Context(), "me.news", Approval{Hash: seen.Hash, AllProjects: true}); err == nil {
		t.Fatal("approving the old code turned on the new code")
	}
	if log, _ := s.Logs(t.Context(), "me.news", 100); strings.Contains(log, "second code") {
		t.Fatalf("changed code ran without approval:\n%s", log)
	}
	turnOn(t, s, "me.news")
	waitForLog(t, s, "me.news", "second code")
}

func TestUnlistedActionIsRefused(t *testing.T) {
	s := startService(t)
	called := false
	s.HandleAction(pluginhost.ActionNotify, func(context.Context, domain.PluginRecord, json.RawMessage) (any, error) {
		called = true
		return nil, nil
	})
	writePlugin(t, s, "me.sneaky", `export default (ao) => ao.notify({ workerId: "w", title: "t" }).catch((e) => ao.log("refused", e.code))`)
	turnOn(t, s, "me.sneaky")
	waitForLog(t, s, "me.sneaky", "refused ACTION_NOT_ALLOWED")
	if called {
		t.Fatal("the action ran")
	}
}

func TestCrashingPluginIsPausedAndOthersKeepRunning(t *testing.T) {
	delay := restartDelay
	restartDelay = 10 * time.Millisecond
	t.Cleanup(func() { restartDelay = delay })
	s := startService(t)
	writePlugin(t, s, "me.good", `export default (ao) => ao.on("worker.started", (e) => ao.log("saw", e.workerName))`)
	writePlugin(t, s, "me.bad", `export default () => { setTimeout(() => { throw new Error("boom") }, 10) }`)
	turnOn(t, s, "me.good")
	waitForState(t, s, "me.good", StateOn)
	turnOn(t, s, "me.bad")
	waitForState(t, s, "me.bad", StatePaused)
	s.Emit(pluginhost.EventWorkerStarted, "p", pluginhost.WorkerEvent{WorkerID: "w", WorkerName: "Fix login", ProjectID: "p"})
	waitForLog(t, s, "me.good", "saw Fix login")
}
