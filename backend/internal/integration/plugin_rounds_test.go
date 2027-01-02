package integration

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

	"github.com/aoagents/agent-orchestrator/backend/internal/cdc"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	pluginsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/plugin"
)

// checksPlugin runs what the worker's folder says: "tests" holds the exit code
// of the tests once they may end, and each file named after a step asks for it.
const checksPlugin = `import { existsSync } from "node:fs"
export default (ao) => ao.on("worker.finished", async (e) => {
	const { folder } = await ao.worker(e.workerId)
	const tests = await e.run("tests", "while [ ! -e tests ]; do sleep 0.02; done; echo 2 tests failed; exit $(cat tests)")
	if (existsSync(folder + "/throw")) throw new Error("no idea")
	if (!tests.ok) return e.sendBack("fix", "Fix the tests: " + tests.output)
	const review = await e.review("look", "accessibility")
	if (review.verdict !== "approved") return
	if (await e.ask("ok", "Happy with this?", ["Yes", "Not yet"]) === "Not yet") await e.sendBack("again", "The user is not happy yet")
})`

type pluginRoundWorld struct {
	*roundWorld
	plugins *pluginsvc.Service
	dir     string
	folder  string
}

func (*pluginRoundWorld) Send(context.Context, domain.SessionID, string, string, string) error {
	return os.ErrInvalid
}
func (*pluginRoundWorld) Sent(context.Context, domain.SessionRecord, string) (sent, repeatable bool, err error) {
	return false, false, os.ErrInvalid
}
func (*pluginRoundWorld) Start(context.Context, pluginhost.StartWorkerInput, string) (domain.SessionID, error) {
	return "", os.ErrInvalid
}
func (*pluginRoundWorld) Running(context.Context, string) (int, error)           { return 0, nil }
func (*pluginRoundWorld) Projects(context.Context) ([]pluginhost.Project, error) { return nil, nil }
func (*pluginRoundWorld) List(context.Context, domain.ProjectID) ([]pluginhost.Worker, error) {
	return nil, nil
}
func (w *pluginRoundWorld) Get(_ context.Context, id domain.SessionID) (pluginhost.Worker, error) {
	return pluginhost.Worker{WorkerID: id, ProjectID: "app", Folder: w.folder}, nil
}

func newPluginRoundWorld(t *testing.T) *pluginRoundWorld {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	w := &pluginRoundWorld{roundWorld: newRoundWorld(t, 0), dir: t.TempDir()}
	rec, _, err := w.store.GetSession(w.ctx, w.worker)
	w.must(err)
	w.folder = rec.Metadata.WorkspacePath
	plugin := filepath.Join(w.dir, "plugins", "me.checks")
	w.must(os.MkdirAll(plugin, 0o750))
	w.must(os.WriteFile(filepath.Join(plugin, "index.mjs"), []byte(checksPlugin), 0o600))
	w.must(os.WriteFile(filepath.Join(plugin, "plugin.json"), []byte(`{"id":"me.checks","name":"Checks","version":"1.0.0","api":1,"main":"index.mjs","uses":{"events":["worker.finished"],"actions":["run","review","ask","sendBack"]}}`), 0o600))
	w.startPlugins()
	found, err := w.plugins.Get(w.ctx, "me.checks")
	w.must(err)
	_, err = w.plugins.TurnOn(w.ctx, "me.checks", pluginsvc.Approval{Hash: found.Hash, AllProjects: true})
	w.must(err)
	return w
}

func (w *pluginRoundWorld) startPlugins() {
	w.t.Helper()
	w.plugins = pluginsvc.New(pluginsvc.Deps{
		Store: w.store, Dir: filepath.Join(w.dir, "plugins"), RunDir: filepath.Join(w.dir, "run"), AppVersion: "1.0.0", Workers: w, Rounds: w.reviews,
		Node:                func(context.Context) (string, error) { return exec.LookPath("node") },
		Notify:              w.notices.Notify,
		ResolveNotification: func(context.Context, ports.NotificationResolution) error { return nil },
		Log:                 slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	w.must(w.plugins.Start())
	w.t.Cleanup(w.plugins.Close)
}

func (w *pluginRoundWorld) finish() {
	w.t.Helper()
	now := time.Now()
	w.must(w.store.RecordWorkerTurnStarted(w.ctx, w.worker, now))
	w.must(w.store.RecordWorkerTurnEnded(w.ctx, w.worker, now))
	w.plugins.Observe(cdc.Event{})
}

func (w *pluginRoundWorld) write(name, text string) {
	w.t.Helper()
	w.must(os.WriteFile(filepath.Join(w.folder, name), []byte(text), 0o600))
}

func (w *pluginRoundWorld) until(what string, ok func() bool) {
	w.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	flows, _ := w.plugins.Workflows(w.ctx, w.worker)
	dump, _ := json.Marshal(flows)
	w.t.Fatalf("never saw %s: %s", what, dump)
}

func (w *pluginRoundWorld) plugin() domain.RoundPlugin {
	w.t.Helper()
	rounds, err := w.store.ListReviewRoundsBySession(w.ctx, w.worker)
	w.must(err)
	var newest domain.RoundPlugin
	for _, round := range rounds {
		for _, plugin := range round.Plugins {
			newest = plugin
		}
	}
	return newest
}

func (w *pluginRoundWorld) untilPlugin(want domain.RoundPluginStatus) {
	w.t.Helper()
	w.until("the plugin "+string(want), func() bool { return w.plugin().Status == want })
}

func (w *pluginRoundWorld) answer(answer string) {
	w.t.Helper()
	w.must(w.plugins.Answer(w.ctx, w.plugin().WorkflowID, "ok", answer))
}

func TestPluginJoinsTheReviewRound(t *testing.T) {
	w := newPluginRoundWorld(t)
	w.finish()
	w.untilPlugin(domain.RoundPluginRunning)
	w.advance()
	w.wantCombined(domain.CombinedReviewReviewing)
	w.sweep()
	w.advance()
	w.failCI()
	w.submit("Security", domain.VerdictChangesRequested, "Remove the token from the log")
	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(0)

	w.write("tests", "1")
	w.untilPlugin(domain.RoundPluginChangesRequested)
	w.advance()
	w.advance()
	w.wantSent(1)
	for _, want := range []string{"3 updates", "undefined: foo", "Remove the token from the log", "Checks sent your work back.", "Fix the tests: 2 tests failed"} {
		if !strings.Contains(w.inbox.sent[0], want) {
			t.Errorf("the message lacks %q:\n%s", want, w.inbox.sent[0])
		}
	}
	w.wantCombined(domain.CombinedReviewChangesRequested)
	w.advance()
	w.wantSent(1)
}

func TestPluginStartsAReviewerAndStopsHoldingTheRoundWhenItAsks(t *testing.T) {
	w := newPluginRoundWorld(t)
	w.write("tests", "0")
	w.finish()
	w.sweep()
	w.advance()
	w.submit("Security", domain.VerdictApproved, "")
	w.submit("Performance", domain.VerdictApproved, "")
	w.until("the reviewer the plugin starts", func() bool { return w.entry("Accessibility").RunID != "" })
	if got := w.entry("Accessibility").Status; got != domain.RoundReviewerRunning {
		t.Fatalf("Accessibility is %q", got)
	}

	w.plugins.Close()
	w.restart()
	w.startPlugins()
	w.advance()
	w.submit("Accessibility", domain.VerdictApproved, "Fine")
	w.untilPlugin(domain.RoundPluginAsking)
	w.advance()
	w.wantCombined(domain.CombinedReviewApproved)
	if len(w.launcher.spawned) != 3 {
		t.Fatalf("started %v, want each reviewer once", w.launcher.spawned)
	}
	rounds, err := w.store.ListUndeliveredReviewRounds(w.ctx)
	w.must(err)
	if len(rounds) != 0 {
		t.Fatalf("a question holds the round: %+v", rounds)
	}

	w.answer("Not yet")
	w.untilPlugin(domain.RoundPluginChangesRequested)
	w.advance()
	w.advance()
	w.wantSent(1)
	if !strings.Contains(w.inbox.sent[0], "The user is not happy yet") {
		t.Fatalf("message = %s", w.inbox.sent[0])
	}
	w.wantCombined(domain.CombinedReviewChangesRequested)
}

func TestFailedPluginLeavesTheReviewIncomplete(t *testing.T) {
	w := newPluginRoundWorld(t)
	w.write("tests", "0")
	w.write("throw", "")
	w.finish()
	w.sweep()
	w.advance()
	w.submit("Security", domain.VerdictApproved, "")
	w.submit("Performance", domain.VerdictApproved, "")
	w.untilPlugin(domain.RoundPluginFailed)
	w.advance()
	w.wantCombined(domain.CombinedReviewIncomplete)
	runs, err := w.store.ListCurrentHeadReviewRunsForSession(w.ctx, w.worker)
	w.must(err)
	incomplete := false
	for _, run := range runs {
		incomplete = incomplete || run.Status == domain.ReviewRunCancelled
	}
	if !incomplete {
		t.Fatalf("the board does not hear that the plugin failed: %+v", runs)
	}

	w.must(os.Remove(filepath.Join(w.folder, "throw")))
	w.must(w.plugins.Retry(w.ctx, w.plugin().WorkflowID))
	w.until("the review after a retry", func() bool { return w.entry("Accessibility").RunID != "" })
	w.wantCombined(domain.CombinedReviewReviewing)
	w.wantSent(0)
}
