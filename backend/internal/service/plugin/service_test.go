package plugin

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

// world is everything around the service that outlives a quit.
type world struct {
	store *sqlite.Store
	deps  Deps

	mu            sync.Mutex
	notifications []ports.NotificationIntent
	sent          []string
	arrived       bool
}

func (w *world) Send(_ context.Context, _ domain.SessionID, message, _, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sent = append(w.sent, message)
	return nil
}

func (w *world) Sent(context.Context, domain.SessionRecord, string) (sent, repeatable bool, err error) {
	return w.arrived, false, nil
}

func (*world) Start(context.Context, pluginhost.StartWorkerInput, string) (domain.SessionID, error) {
	return "", nil
}
func (*world) Running(context.Context, string) (int, error)           { return 0, nil }
func (*world) Projects(context.Context) ([]pluginhost.Project, error) { return nil, nil }
func (*world) List(context.Context, domain.ProjectID) ([]pluginhost.Worker, error) {
	return nil, nil
}
func (*world) Get(context.Context, domain.SessionID) (pluginhost.Worker, error) {
	return pluginhost.Worker{}, nil
}

func (w *world) notified(kind domain.NotificationType) []ports.NotificationIntent {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []ports.NotificationIntent
	for _, n := range w.notifications {
		if n.Type == kind {
			out = append(out, n)
		}
	}
	return out
}

func newWorld(t *testing.T) *world {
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
	w := &world{store: store}
	w.deps = Deps{
		Store: store, Dir: t.TempDir(), RunDir: t.TempDir(), AppVersion: "1.0.0", Workers: w, Rounds: reviewsvc.New(nil, store),
		Node: func(context.Context) (string, error) { return node, nil },
		Notify: func(_ context.Context, intent ports.NotificationIntent) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notifications = append(w.notifications, intent)
			return nil
		},
		ResolveNotification: func(context.Context, ports.NotificationResolution) error { return nil },
		Log:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return w
}

func (w *world) start(t *testing.T) *Service {
	t.Helper()
	s := New(w.deps)
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func startService(t *testing.T) *Service {
	t.Helper()
	return newWorld(t).start(t)
}

func writePlugin(t *testing.T, s *Service, id, code string) {
	t.Helper()
	dir := filepath.Join(s.deps.Dir, id)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	manifest := `{"id":"` + id + `","name":"Test","version":"1.0.0","api":1,"main":"index.mjs","uses":{"events":["worker.started","worker.finished"],"actions":["run","ask","sendBack"]}}`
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
	w := newWorld(t)
	s := w.start(t)
	writePlugin(t, s, "me.sneaky", `export default (ao) => ao.notify({ workerId: "w", title: "t" }).catch((e) => ao.log("refused", e.code))`)
	turnOn(t, s, "me.sneaky")
	waitForLog(t, s, "me.sneaky", "refused ACTION_NOT_ALLOWED")
	if len(w.notified(domain.NotificationOrchestratorMessage)) > 0 {
		t.Fatal("the action ran")
	}
}

func TestCrashingPluginIsPausedAndOthersKeepRunning(t *testing.T) {
	delay := restartDelay
	restartDelay = 10 * time.Millisecond
	t.Cleanup(func() { restartDelay = delay })
	w := newWorld(t)
	s := w.start(t)
	writePlugin(t, s, "me.good", `export default (ao) => ao.on("worker.started", (e) => ao.log("saw", e.workerName))`)
	writePlugin(t, s, "me.bad", `export default () => { setTimeout(() => { throw new Error("boom") }, 10) }`)
	turnOn(t, s, "me.good")
	waitForState(t, s, "me.good", StateOn)
	turnOn(t, s, "me.bad")
	waitForState(t, s, "me.bad", StatePaused)
	w.addWorker(t, "Fix login")
	s.Observe(cdc.Event{})
	waitForLog(t, s, "me.good", "saw Fix login")
}

func (w *world) addWorker(t *testing.T, name string) domain.SessionRecord {
	t.Helper()
	if err := w.store.UpsertProject(t.Context(), domain.ProjectRecord{ID: "app", Path: t.TempDir(), RegisteredAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	worker, err := w.store.CreateSession(t.Context(), domain.SessionRecord{
		ProjectID: "app", Kind: domain.KindWorker, Harness: domain.HarnessClaudeCode, DisplayName: name,
		Activity: domain.Activity{State: domain.ActivityActive, LastActivityAt: time.Now()},
		Metadata: domain.SessionMetadata{Branch: "x", WorkspacePath: t.TempDir()}, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return worker
}

// finishTurn makes a worker do something and stop again.
func (w *world) finishTurn(t *testing.T, s *Service, id domain.SessionID) {
	t.Helper()
	rec, _, err := w.store.GetSession(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	rec.Activity = domain.Activity{State: domain.ActivityIdle, LastActivityAt: now.Add(-finishedAfter)}
	if err := errors.Join(
		w.store.RecordWorkerTurnStarted(t.Context(), id, now), w.store.RecordWorkerTurnEnded(t.Context(), id, now), w.store.UpdateSession(t.Context(), rec),
	); err != nil {
		t.Fatal(err)
	}
	s.Observe(cdc.Event{})
}

func waitForWorkflow(t *testing.T, s *Service, worker domain.SessionID, what string, ok func(Workflow) bool) Workflow {
	t.Helper()
	var all []Workflow
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var err error
		if all, err = s.Workflows(t.Context(), worker); err != nil {
			t.Fatal(err)
		}
		if len(all) > 0 && ok(all[0]) {
			return all[0]
		}
	}
	t.Fatalf("no workflow %s: %+v", what, all)
	return Workflow{}
}

func ended(state domain.PluginWorkflowState) func(Workflow) bool {
	return func(w Workflow) bool { return w.State == state }
}

func at(step int, state domain.PluginStepState) func(Workflow) bool {
	return func(w Workflow) bool { return len(w.Steps) == step && w.Steps[step-1].State == state }
}

const checksPlugin = `export default (ao) => ao.on("worker.finished", async (e) => {
	await e.step("first", () => ao.log("first step ran"))
	const tests = await e.run("tests", "echo run >> runs; while [ ! -e go ]; do sleep 0.05; done; echo 2 failed; exit 1")
	const answer = await e.ask("look", "Send it back?", ["Send back", "Leave"])
	if (!tests.ok && answer === "Send back") await e.sendBack("fix", "Fix this: " + tests.output)
})`

func TestWorkflowSurvivesQuitAtEveryStep(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	runs := func() int {
		data, _ := os.ReadFile(filepath.Join(worker.Metadata.WorkspacePath, "runs"))
		return strings.Count(string(data), "run")
	}
	writePlugin(t, s, "me.checks", checksPlugin)
	turnOn(t, s, "me.checks")
	waitForState(t, s, "me.checks", StateOn)
	w.finishTurn(t, s, worker.ID)
	for deadline := time.Now().Add(30 * time.Second); runs() == 0 && time.Now().Before(deadline); {
		time.Sleep(20 * time.Millisecond)
	}

	s.Close()
	s = w.start(t)
	if err := os.WriteFile(filepath.Join(worker.Metadata.WorkspacePath, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	waitForWorkflow(t, s, worker.ID, "asks", at(3, domain.PluginStepWaiting))
	if n := runs(); n != 2 {
		t.Fatalf("the cut-off command ran %d times, want 2", n)
	}

	s.Close()
	s = w.start(t)
	waitForState(t, s, "me.checks", StateOn)
	workflow := waitForWorkflow(t, s, worker.ID, "still asks", at(3, domain.PluginStepWaiting))
	if err := s.Answer(t.Context(), workflow.ID, "look", "Send back"); err != nil {
		t.Fatal(err)
	}
	waitForWorkflow(t, s, worker.ID, "sent back", ended(domain.PluginWorkflowSentBack))

	s.Close()
	s = w.start(t)
	waitForState(t, s, "me.checks", StateOn)
	s.Close()
	if n := runs(); n != 2 {
		t.Fatalf("a finished command ran again: %d runs", n)
	}
	if !slices.Equal(w.sent, []string{"Fix this: 2 failed\n"}) {
		t.Fatalf("messages = %q, want one", w.sent)
	}
	if log, _ := s.Logs(t.Context(), "me.checks", 100); strings.Count(log, "first step ran") != 1 {
		t.Fatalf("a finished step ran again:\n%s", log)
	}
}

func TestMessageCutOffByCrashIsNotSentAgain(t *testing.T) {
	for _, test := range []struct {
		name    string
		arrived bool
		want    domain.PluginWorkflowState
	}{{"arrived", true, domain.PluginWorkflowSentBack}, {"unknown", false, domain.PluginWorkflowFailed}} {
		t.Run(test.name, func(t *testing.T) {
			w := newWorld(t)
			w.arrived = test.arrived
			s := w.start(t)
			worker := w.addWorker(t, "Fix login")
			writePlugin(t, s, "me.checks", `export default (ao) => ao.on("worker.finished", (e) => e.sendBack("fix", "Fix it"))`)
			turnOn(t, s, "me.checks")
			plugin, err := s.Get(t.Context(), "me.checks")
			if err != nil {
				t.Fatal(err)
			}
			s.Close()
			workflow := domain.PluginWorkflow{
				ID: "w-1", PluginID: "me.checks", CodeHash: plugin.Hash, SessionID: worker.ID, ProjectID: "app",
				Event: pluginhost.EventWorkerFinished, Data: []byte(`{}`), TurnAt: time.Now(), CreatedAt: time.Now(),
			}
			rec, _, _ := w.store.GetSession(t.Context(), worker.ID)
			rec.Activity.State = domain.ActivityIdle
			if err := errors.Join(
				w.store.UpdateSession(t.Context(), rec),
				w.store.RecordPluginEvent(t.Context(), "me.checks", domain.PluginSeen{Subject: "x", Value: "y", SessionID: worker.ID}, &workflow),
				w.store.StartPluginStep(t.Context(), domain.PluginStep{
					WorkflowID: "w-1", Name: "fix", Kind: pluginhost.ActionSendBack, State: domain.PluginStepRunning, StartedAt: time.Now(),
				}),
			); err != nil {
				t.Fatal(err)
			}
			s = w.start(t)
			waitForWorkflow(t, s, worker.ID, "ended", ended(test.want))
			if len(w.sent) > 0 {
				t.Fatalf("sent again: %q", w.sent)
			}
		})
	}
}

func TestWorkflowStopsAfterFiveSendBacks(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	writePlugin(t, s, "me.checks", `export default (ao) => ao.on("worker.finished", (e) => e.sendBack("fix", "Fix it"))`)
	turnOn(t, s, "me.checks")
	waitForState(t, s, "me.checks", StateOn)
	for range maxSendBacks {
		before, _ := s.Workflows(t.Context(), worker.ID)
		w.finishTurn(t, s, worker.ID)
		waitForWorkflow(t, s, worker.ID, "sent back", func(got Workflow) bool {
			return got.State == domain.PluginWorkflowSentBack && (len(before) == 0 || got.ID != before[0].ID)
		})
	}
	w.finishTurn(t, s, worker.ID)
	waitForWorkflow(t, s, worker.ID, "stopped", ended(domain.PluginWorkflowFailed))
	s.Close()
	if len(w.sent) != maxSendBacks || len(w.notified(domain.NotificationPluginFailed)) != 1 {
		t.Fatalf("%d messages and %d notifications", len(w.sent), len(w.notified(domain.NotificationPluginFailed)))
	}
}

func TestFailedWorkflowRetriesFromLastFinishedStep(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	writePlugin(t, s, "me.checks", `export default (ao) => ao.on("worker.finished", async (e) => {
		await e.run("count", "echo run >> runs")
		await e.run("slow", "test -e go || sleep 30", { timeoutMinutes: 0.005 })
	})`)
	turnOn(t, s, "me.checks")
	waitForState(t, s, "me.checks", StateOn)
	w.finishTurn(t, s, worker.ID)
	failed := waitForWorkflow(t, s, worker.ID, "failed", ended(domain.PluginWorkflowFailed))
	if !strings.HasPrefix(failed.Reason, "slow: ") || len(w.sent) > 0 {
		t.Fatalf("reason %q, messages %q", failed.Reason, w.sent)
	}
	if err := os.WriteFile(filepath.Join(worker.Metadata.WorkspacePath, "go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Retry(t.Context(), failed.ID); err != nil {
		t.Fatal(err)
	}
	waitForWorkflow(t, s, worker.ID, "passed", ended(domain.PluginWorkflowPassed))
	s.Close()
	if notified := w.notified(domain.NotificationPluginFailed); len(notified) != 1 {
		t.Fatalf("notifications %v", notified)
	}
	if data, _ := os.ReadFile(filepath.Join(worker.Metadata.WorkspacePath, "runs")); strings.Count(string(data), "run") != 1 {
		t.Fatalf("a finished step ran again: %q", data)
	}
}

func TestWorkflowIsCancelledWhenTheWorkerStartsAgain(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	writePlugin(t, s, "me.checks", `export default (ao) => ao.on("worker.finished", (e) => e.ask("look", "Fine?", ["Yes"]))`)
	turnOn(t, s, "me.checks")
	waitForState(t, s, "me.checks", StateOn)
	w.finishTurn(t, s, worker.ID)
	open := waitForWorkflow(t, s, worker.ID, "asks", at(1, domain.PluginStepWaiting))
	if err := w.store.RecordWorkerTurnStarted(t.Context(), worker.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	s.Observe(cdc.Event{})
	waitForWorkflow(t, s, worker.ID, "cancelled", ended(domain.PluginWorkflowCancelled))
	if err := s.Answer(t.Context(), open.ID, "look", "Yes"); err == nil {
		t.Fatal("a cancelled workflow took an answer")
	}
}

func TestCrashContinuesFromLastSavedStep(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	writePlugin(t, s, "me.checks", `import { existsSync, writeFileSync } from "node:fs"
	export default (ao) => ao.on("worker.finished", async (e) => {
		const { output } = await e.run("count", "echo run >> runs; pwd")
		const mark = output.trim() + "/crashed"
		if (!existsSync(mark)) { writeFileSync(mark, ""); process.exit(7) }
		await e.ask("look", "Fine?", ["Yes"])
	})`)
	turnOn(t, s, "me.checks")
	waitForState(t, s, "me.checks", StateOn)
	w.finishTurn(t, s, worker.ID)
	waitForWorkflow(t, s, worker.ID, "asks after the crash", at(2, domain.PluginStepWaiting))
	if data, _ := os.ReadFile(filepath.Join(worker.Metadata.WorkspacePath, "runs")); strings.Count(string(data), "run") != 1 {
		t.Fatalf("a finished step ran again: %q", data)
	}
}

func TestCommandForADockerWorkerNeverRunsOutsideItsContainer(t *testing.T) {
	w := newWorld(t)
	s := w.start(t)
	worker := w.addWorker(t, "Fix login")
	worker.Metadata.WorkspacePath = filepath.Join(t.TempDir(), box.DockerDir, "app", string(worker.ID))
	if err := errors.Join(os.MkdirAll(worker.Metadata.WorkspacePath, 0o750), w.store.UpdateSession(t.Context(), worker)); err != nil {
		t.Fatal(err)
	}
	box.UseDocker(func(context.Context, string, string, []string, []string) ([]string, error) {
		return []string{"/bin/echo", "in the container"}, nil
	})
	in := pluginhost.RunInput{Command: "touch escaped", TimeoutMinutes: 1}
	if result, err := s.runCommand(t.Context(), worker.ID, in); err != nil || result.Output != "in the container\n" {
		t.Errorf("result = %+v, %v", result, err)
	}
	box.UseDocker(func(context.Context, string, string, []string, []string) ([]string, error) {
		return nil, ports.ErrDockerUnavailable
	})
	if _, err := s.runCommand(t.Context(), worker.ID, in); err == nil {
		t.Error("the command ran without its container")
	}
	if _, err := os.Stat(filepath.Join(worker.Metadata.WorkspacePath, "escaped")); err == nil {
		t.Error("the command ran on the computer")
	}
}
