// Package prreminder checks that a worker that finished opened a pull request,
// in projects that ask for one. It reminds the worker once, then tells the user.
package prreminder

import (
	"cmp"
	"context"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

const (
	sweepInterval = 30 * time.Second
	// afterDone leaves the pull request observer time to see a new pull request.
	afterDone = time.Minute
	// afterQuiet is the wait after a turn that ended without a done report. It is
	// shorter than orchestratorevent.SilentStopAfter, so the worker is asked first.
	afterQuiet = 3 * time.Minute
	// unansweredAfter is how long a reminder may wait for the worker to start on it.
	unansweredAfter = 10 * time.Minute
	excerptLimit    = 300
)

// Store holds the facts the checker reads and the reminders it writes.
type Store interface {
	ListProjects(ctx context.Context) ([]domain.ProjectRecord, error)
	ListLiveSessions(ctx context.Context) ([]domain.SessionRecord, error)
	ListWorkerTurns(ctx context.Context) (map[domain.SessionID]domain.WorkerTurn, error)
	GetLatestReportBySession(ctx context.Context, id domain.SessionID) (domain.ReportRecord, bool, error)
	ListPullRequestReminderProjects(ctx context.Context) (map[domain.ProjectID]time.Time, error)
	StartPullRequestReminders(ctx context.Context, id domain.ProjectID, since time.Time) error
	StopPullRequestReminders(ctx context.Context, id domain.ProjectID) error
	ListPullRequestReminders(ctx context.Context) (map[domain.SessionID]domain.PullRequestReminder, error)
	PutPullRequestReminder(ctx context.Context, r domain.PullRequestReminder) error
}

// Deps are the checker's collaborators.
type Deps struct {
	Store Store
	// Unpublished reads a worker's changes that no pull request covers.
	Unpublished func(ctx context.Context, id domain.SessionID) (domain.UnpublishedWork, error)
	// Send messages an idle worker, and reports false when it cannot take the message now.
	Send   func(ctx context.Context, id domain.SessionID, message string) (bool, error)
	Notify func(ctx context.Context, intent ports.NotificationIntent) error
	Now    func() time.Time
	Logger *slog.Logger
}

// Checker finds finished workers without a pull request.
type Checker struct {
	deps Deps
	// settled holds the end of each worker's last turn that needs no more checks.
	settled map[domain.SessionID]time.Time
}

// New constructs a Checker.
func New(deps Deps) *Checker {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	return &Checker{deps: deps, settled: map[domain.SessionID]time.Time{}}
}

// Start sweeps until ctx ends, and returns its completion signal.
func (c *Checker) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := c.Sweep(ctx); err != nil && ctx.Err() == nil {
					c.deps.Logger.Warn("pull request reminders", "err", err)
				}
			}
		}
	}()
	return done
}

// Sweep checks every live worker once.
func (c *Checker) Sweep(ctx context.Context) error {
	now := c.deps.Now().UTC()
	since, err := c.coveredSince(ctx, now)
	if err != nil || len(since) == 0 {
		return err
	}
	sessions, err := c.deps.Store.ListLiveSessions(ctx)
	if err != nil {
		return err
	}
	turns, err := c.deps.Store.ListWorkerTurns(ctx)
	if err != nil {
		return err
	}
	reminders, err := c.deps.Store.ListPullRequestReminders(ctx)
	if err != nil {
		return err
	}
	live := make(map[domain.SessionID]time.Time, len(c.settled))
	var errs []error
	for i := range sessions {
		rec := &sessions[i]
		if at, ok := c.settled[rec.ID]; ok {
			live[rec.ID] = at
		}
		start, on := since[rec.ProjectID]
		turn := turns[rec.ID]
		if !on || !turn.StartedAt.After(start) || !checkable(rec) {
			continue
		}
		reminder := reminders[rec.ID]
		reminder.SessionID = rec.ID
		settled, err := c.check(ctx, rec, turn, reminder, now)
		if err != nil {
			errs = append(errs, errors.Errorf("worker %s: %w", rec.ID, err))
		}
		if settled {
			live[rec.ID] = turn.EndedAt
		}
	}
	c.settled = live
	return errors.Join(errs...)
}

// coveredSince returns, per project with the setting on, when it was turned on.
// Turns before that are left alone, so turning it on does not wake old workers.
func (c *Checker) coveredSince(ctx context.Context, now time.Time) (map[domain.ProjectID]time.Time, error) {
	projects, err := c.deps.Store.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	since, err := c.deps.Store.ListPullRequestReminderProjects(ctx)
	if err != nil {
		return nil, err
	}
	for i := range projects {
		id := domain.ProjectID(projects[i].ID)
		_, known := since[id]
		switch on := projects[i].Config.OpenPRWhenDone; {
		case on && !known:
			// A worker may have started between the save and this sweep.
			since[id] = now.Add(-2 * sweepInterval)
			err = c.deps.Store.StartPullRequestReminders(ctx, id, since[id])
		case !on && known:
			delete(since, id)
			err = c.deps.Store.StopPullRequestReminders(ctx, id)
		}
		if err != nil {
			return nil, err
		}
	}
	return since, nil
}

// checkable reports an idle worker that works in a checkout of its own and can open a pull request.
func checkable(rec *domain.SessionRecord) bool {
	return rec.Kind == domain.KindWorker && !rec.IsTerminated && !rec.IsTaskPreparation && !rec.ProvisionState.IsProvisioning() &&
		rec.Activity.State == domain.ActivityIdle && rec.RequestedOutput == "" && rec.Metadata.ImportSource == nil &&
		(rec.CloudOrigin == nil || !rec.CloudOrigin.Walled)
}

// check judges one worker, and reports whether its last turn needs no more checks.
func (c *Checker) check(ctx context.Context, rec *domain.SessionRecord, turn domain.WorkerTurn, reminder domain.PullRequestReminder, now time.Time) (bool, error) {
	if turn.EndedAt.IsZero() || !reminder.SkippedAt.IsZero() || c.settled[rec.ID].Equal(turn.EndedAt) {
		return false, nil
	}
	finished, err := c.finished(ctx, rec.ID, turn, now)
	if err != nil || !finished {
		return false, err
	}
	waiting := !reminder.RemindedAt.IsZero() && reminder.NotifiedAt.IsZero()
	if waiting && turn.StartedAt.Before(reminder.RemindedAt) && now.Sub(reminder.RemindedAt) < unansweredAfter {
		return false, nil
	}
	work, err := c.deps.Unpublished(ctx, rec.ID)
	if err != nil {
		return false, err
	}
	switch {
	case len(work.Repos) == 0:
		if reminder.RemindedAt.IsZero() {
			return true, nil
		}
		return true, c.deps.Store.PutPullRequestReminder(ctx, domain.PullRequestReminder{SessionID: rec.ID})
	case waiting:
		if err := c.deps.Notify(ctx, missingNotification(rec, work, reminder, now)); err != nil {
			return false, err
		}
		reminder.NotifiedAt, reminder.Changes = now, work.Changes
		return true, c.deps.Store.PutPullRequestReminder(ctx, reminder)
	case reminder.RemindedAt.IsZero() || (turn.StartedAt.After(reminder.NotifiedAt) && work.Changes != reminder.Changes):
		sent, err := c.deps.Send(ctx, rec.ID, reminderMessage(work))
		if !sent {
			return false, err
		}
		if err != nil {
			c.deps.Logger.Warn("pull request reminder may not have arrived", "session", rec.ID, "err", err)
		}
		return false, c.deps.Store.PutPullRequestReminder(ctx, domain.PullRequestReminder{SessionID: rec.ID, RemindedAt: now, Changes: work.Changes})
	}
	return true, nil
}

// finished reports a turn that ended long enough ago, unless the worker said it is stuck or waiting.
func (c *Checker) finished(ctx context.Context, id domain.SessionID, turn domain.WorkerTurn, now time.Time) (bool, error) {
	quiet := now.Sub(turn.EndedAt)
	if quiet < afterDone {
		return false, nil
	}
	report, found, err := c.deps.Store.GetLatestReportBySession(ctx, id)
	if err != nil {
		return false, err
	}
	if found && !report.CreatedAt.Before(turn.StartedAt) {
		switch report.State {
		case domain.ReportDone:
			return true, nil
		case domain.ReportNeedsInput, domain.ReportStuck, domain.ReportBlocked, domain.ReportWaiting:
			return false, nil
		}
	}
	return quiet >= afterQuiet, nil
}

func namedRepos(work domain.UnpublishedWork) string {
	return strings.TrimSpace(strings.Join(work.Repos, ", "))
}

func reminderMessage(work domain.UnpublishedWork) string {
	where, open := "", "open the pull request"
	if repos := namedRepos(work); repos != "" {
		where, open = " in "+repos, "open a pull request in each of those repositories"
	}
	return "Your turn ended with code changes" + where + ", but there is no pull request. This project asks for one when a task is done (on GitLab, a merge request).\n\n" +
		"- If the work is finished and tested, commit it, push your branch and " + open + " now.\n" +
		"- If it is already open, attach it with `ao session claim-pr <url> --no-takeover`.\n" +
		"- If you were told not to open one, or these changes are not meant to be published, run `ao session skip-pr`.\n" +
		"- If the work is not finished, do not open one. Say what is left or what you are waiting for."
}

func missingNotification(rec *domain.SessionRecord, work domain.UnpublishedWork, reminder domain.PullRequestReminder, now time.Time) ports.NotificationIntent {
	body := "It changed code"
	if repos := namedRepos(work); repos != "" {
		body += " in " + repos
	}
	body += " and was reminded once, but there is still no pull request."
	if said := excerpt(rec.Metadata.LatestAssistantUpdate); said != "" {
		body += "\n\nIts last message: " + said
	}
	return ports.NotificationIntent{
		Type: domain.NotificationPullRequestMissing, SessionID: rec.ID, ProjectID: rec.ProjectID, SessionDisplayName: rec.DisplayName, CreatedAt: now,
		SourceKey: "pull_request_missing:" + string(rec.ID) + ":" + strconv.FormatInt(reminder.RemindedAt.UnixNano(), 36),
		Title:     cmp.Or(strings.TrimSpace(rec.DisplayName), string(rec.ID)) + " finished without a pull request",
		Body:      body,
	}
}

func excerpt(text string) string {
	text = strings.Join(strings.Fields(domain.SanitizeControlChars(text)), " ")
	if runes := []rune(text); len(runes) > excerptLimit {
		return string(runes[:excerptLimit-1]) + "…"
	}
	return text
}
