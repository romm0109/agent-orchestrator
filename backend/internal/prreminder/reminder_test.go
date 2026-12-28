package prreminder

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

type fixture struct {
	t         *testing.T
	now       time.Time
	on        bool
	session   domain.SessionRecord
	turn      domain.WorkerTurn
	report    domain.ReportRecord
	since     map[domain.ProjectID]time.Time
	reminders map[domain.SessionID]domain.PullRequestReminder
	work      domain.UnpublishedWork
	busy      bool
	sent      []string
	notified  []ports.NotificationIntent
	checker   *Checker
}

func (f *fixture) ListProjects(context.Context) ([]domain.ProjectRecord, error) {
	return []domain.ProjectRecord{{ID: "p", Config: domain.ProjectConfig{OpenPRWhenDone: f.on}}}, nil
}

func (f *fixture) ListLiveSessions(context.Context) ([]domain.SessionRecord, error) {
	return []domain.SessionRecord{f.session}, nil
}

func (f *fixture) ListWorkerTurns(context.Context) (map[domain.SessionID]domain.WorkerTurn, error) {
	return map[domain.SessionID]domain.WorkerTurn{f.session.ID: f.turn}, nil
}

func (f *fixture) GetLatestReportBySession(context.Context, domain.SessionID) (domain.ReportRecord, bool, error) {
	return f.report, f.report.State != "", nil
}

func (f *fixture) ListPullRequestReminderProjects(context.Context) (map[domain.ProjectID]time.Time, error) {
	return f.since, nil
}

func (f *fixture) StartPullRequestReminders(_ context.Context, id domain.ProjectID, since time.Time) error {
	f.since[id] = since
	return nil
}

func (f *fixture) StopPullRequestReminders(_ context.Context, id domain.ProjectID) error {
	delete(f.since, id)
	return nil
}

func (f *fixture) ListPullRequestReminders(context.Context) (map[domain.SessionID]domain.PullRequestReminder, error) {
	return f.reminders, nil
}

func (f *fixture) PutPullRequestReminder(_ context.Context, r domain.PullRequestReminder) error {
	f.reminders[r.SessionID] = r
	return nil
}

// newFixture returns a worker that starts a task just after the setting was turned on.
func newFixture(t *testing.T) *fixture {
	f := &fixture{
		t: t, on: true, now: time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC),
		session:   domain.SessionRecord{ID: "w", ProjectID: "p", Kind: domain.KindWorker, DisplayName: "Fix login"},
		since:     map[domain.ProjectID]time.Time{},
		reminders: map[domain.SessionID]domain.PullRequestReminder{},
		work:      domain.UnpublishedWork{Repos: []string{""}, Changes: "a"},
	}
	f.restart()
	f.sweep()
	f.runTurn()
	return f
}

func (f *fixture) restart() {
	f.checker = New(Deps{
		Store:       f,
		Unpublished: func(context.Context, domain.SessionID) (domain.UnpublishedWork, error) { return f.work, nil },
		Send: func(_ context.Context, _ domain.SessionID, message string) (bool, error) {
			if f.busy {
				return false, nil
			}
			f.sent = append(f.sent, message)
			return true, nil
		},
		Notify: func(_ context.Context, intent ports.NotificationIntent) error {
			f.notified = append(f.notified, intent)
			return nil
		},
		Now: func() time.Time { return f.now },
	})
}

func (f *fixture) runTurn() {
	f.now = f.now.Add(time.Second)
	f.turn = domain.WorkerTurn{SessionID: "w", StartedAt: f.now}
	f.now = f.now.Add(time.Minute)
	f.turn.EndedAt = f.now
	f.session.Activity.State = domain.ActivityIdle
}

func (f *fixture) sweep() {
	f.t.Helper()
	if err := f.checker.Sweep(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) after(d time.Duration) {
	f.t.Helper()
	f.now = f.now.Add(d)
	f.sweep()
}

func (f *fixture) want(reminders, notifications int) {
	f.t.Helper()
	if len(f.sent) != reminders || len(f.notified) != notifications {
		f.t.Fatalf("sent %d reminders and %d notifications, want %d and %d", len(f.sent), len(f.notified), reminders, notifications)
	}
}

func TestRemindsOnceThenNotifiesOnce(t *testing.T) {
	f := newFixture(t)
	f.after(time.Minute)
	f.want(0, 0)
	f.after(2 * time.Minute)
	f.want(1, 0)
	f.restart()
	f.after(time.Minute)
	f.want(1, 0)
	f.runTurn()
	f.after(afterQuiet)
	f.want(1, 1)
	if n := f.notified[0]; n.Type != domain.NotificationPullRequestMissing || !strings.HasPrefix(n.Title, "Fix login ") {
		t.Fatalf("notification = %+v", n)
	}
	f.restart()
	f.after(time.Hour)
	f.runTurn()
	f.after(time.Hour)
	f.want(1, 1)
	f.work.Changes = "b"
	f.runTurn()
	f.after(time.Hour)
	f.want(2, 1)
}

func TestNotifiesWhenTheReminderIsNotAnswered(t *testing.T) {
	f := newFixture(t)
	f.after(afterQuiet)
	f.after(unansweredAfter - time.Second)
	f.want(1, 0)
	f.after(time.Second)
	f.want(1, 1)
}

func TestAPullRequestAfterTheReminderStartsOver(t *testing.T) {
	f := newFixture(t)
	f.after(afterQuiet)
	f.work = domain.UnpublishedWork{}
	f.runTurn()
	f.after(afterQuiet)
	f.want(1, 0)
	f.work = domain.UnpublishedWork{Repos: []string{"api", "web"}, Changes: "a"}
	f.runTurn()
	f.after(afterQuiet)
	f.want(2, 0)
	if !strings.Contains(f.sent[1], "in api, web") || !strings.Contains(f.sent[1], "in each of those repositories") {
		t.Fatalf("reminder = %q", f.sent[1])
	}
}

func TestABusyWorkerIsRemindedLater(t *testing.T) {
	f := newFixture(t)
	f.busy = true
	f.after(afterQuiet)
	f.want(0, 0)
	f.busy = false
	f.after(sweepInterval)
	f.want(1, 0)
}

func TestReportsDecideWhenAWorkerIsFinished(t *testing.T) {
	for state, reminders := range map[domain.ReportState]int{
		domain.ReportDone: 1, domain.ReportNeedsInput: 0, domain.ReportStuck: 0, domain.ReportBlocked: 0, domain.ReportWaiting: 0,
	} {
		t.Run(string(state), func(t *testing.T) {
			f := newFixture(t)
			f.report = domain.ReportRecord{State: state, CreatedAt: f.turn.EndedAt}
			f.after(afterDone)
			f.want(reminders, 0)
			if reminders == 0 {
				f.after(time.Hour)
				f.want(0, 0)
			}
		})
	}
}

func TestLeavesOtherSessionsAlone(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"setting off":        func(f *fixture) { f.on = false },
		"no changes":         func(f *fixture) { f.work = domain.UnpublishedWork{} },
		"skipped":            func(f *fixture) { f.reminders["w"] = domain.PullRequestReminder{SessionID: "w", SkippedAt: f.now} },
		"orchestrator":       func(f *fixture) { f.session.Kind = domain.KindOrchestrator },
		"working":            func(f *fixture) { f.session.Activity.State = domain.ActivityActive },
		"asks the user":      func(f *fixture) { f.session.Activity.State = domain.ActivityWaitingInput },
		"finished before on": func(f *fixture) { f.turn.StartedAt = f.now.Add(-time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change(f)
			f.after(time.Hour)
			f.after(time.Hour)
			f.want(0, 0)
		})
	}
}
