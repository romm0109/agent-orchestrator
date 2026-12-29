// Package workercheck asks a worker that stopped without a report whether it is
// done, stuck or waiting, and acts on the answer. In projects that ask for it,
// it also checks that a done worker opened a pull request.
package workercheck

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
	sweepInterval = 15 * time.Second
	// afterStop lets a turn's last facts land before the worker is asked.
	afterStop = 10 * time.Second
	// afterDone leaves the pull request observer time to see a new pull request.
	afterDone = time.Minute
	// userGrace leaves a worker alone while the user is chatting with it, and a stopped or failed turn while it may resume.
	userGrace = 5 * time.Minute
	// openingPrompt is how close to its start a worker's prompt counts as its task, not as chatting.
	openingPrompt = time.Minute
	// unansweredAfter is how long a question may wait for the worker to start on it.
	unansweredAfter = 10 * time.Minute
	// undatedWait is how long a waiting report without a time holds.
	undatedWait  = 30 * time.Minute
	maxWaits     = 5
	excerptLimit = 300
	// messageLead marks this package's messages, so one is never taken for the user's.
	messageLead = "PullCrew check: "
)

// Store holds the facts the checker reads and the questions it asked.
type Store interface {
	ListProjects(ctx context.Context) ([]domain.ProjectRecord, error)
	ListLiveSessions(ctx context.Context) ([]domain.SessionRecord, error)
	ListWorkerTurns(ctx context.Context) (map[domain.SessionID]domain.WorkerTurn, error)
	GetLatestReportBySession(ctx context.Context, id domain.SessionID) (domain.ReportRecord, bool, error)
	ListOrchestratorFollowUps(ctx context.Context, projectID domain.ProjectID) ([]domain.OrchestratorFollowUp, error)
	ListInterruptedSessions(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]bool, error)
	ListFailedLatestTurns(ctx context.Context, ids []domain.SessionID) (map[domain.SessionID]string, error)
	ListWorkerQuestionScopes(ctx context.Context) (map[domain.ProjectID]time.Time, error)
	StartWorkerQuestionScope(ctx context.Context, scope domain.ProjectID, since time.Time) error
	StopWorkerQuestionScope(ctx context.Context, scope domain.ProjectID) error
	ListWorkerQuestions(ctx context.Context) (map[domain.SessionID]domain.WorkerQuestion, error)
	PutWorkerQuestion(ctx context.Context, q domain.WorkerQuestion) error
}

// Deps are the checker's collaborators.
type Deps struct {
	Store Store
	// Unpublished reads a worker's changes that no pull request covers.
	Unpublished func(ctx context.Context, id domain.SessionID) (domain.UnpublishedWork, error)
	// Send messages an idle worker, and reports false when it cannot take the message now.
	Send func(ctx context.Context, id domain.SessionID, message string) (bool, error)
	// Tell reports the worker as stopped to the session its own reports go to.
	Tell   func(ctx context.Context, worker domain.SessionRecord, note string) error
	Notify func(ctx context.Context, intent ports.NotificationIntent) error
	Now    func() time.Time
	Logger *slog.Logger
}

// Checker asks stopped workers where they are.
type Checker struct{ deps Deps }

// New constructs a Checker.
func New(deps Deps) *Checker {
	if deps.Now == nil {
		deps.Now = time.Now
	}
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	return &Checker{deps: deps}
}

// Start sweeps until ctx ends, and returns its completion signal.
func (c *Checker) Start(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(sweepInterval)
		defer ticker.Stop()
		for {
			if err := c.Sweep(ctx); err != nil && ctx.Err() == nil {
				c.deps.Logger.Warn("worker check", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return done
}

// Sweep checks every live worker once.
func (c *Checker) Sweep(ctx context.Context) error {
	now := c.deps.Now().UTC()
	projects, err := c.deps.Store.ListProjects(ctx)
	if err != nil {
		return err
	}
	since, err := c.scopes(ctx, projects, now)
	if err != nil {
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
	questions, err := c.deps.Store.ListWorkerQuestions(ctx)
	if err != nil {
		return err
	}
	quietOff := map[domain.ProjectID]bool{}
	for i := range projects {
		quietOff[domain.ProjectID(projects[i].ID)] = projects[i].Config.SilentWorkers == domain.SilentWorkersOff
	}
	orchestrated, listening := map[domain.ProjectID]bool{}, map[domain.SessionID]bool{}
	for i := range sessions {
		if rec := &sessions[i]; !rec.IsTerminated && rec.Activity.State != domain.ActivityExited {
			orchestrated[rec.ProjectID] = orchestrated[rec.ProjectID] || rec.Kind == domain.KindOrchestrator
			listening[rec.ID] = rec.Kind != domain.KindOrchestrator
		}
	}
	var errs []error
	for i := range sessions {
		rec := &sessions[i]
		turn, question := turns[rec.ID], questions[rec.ID]
		if !stopped(rec) || !turn.EndedAt.After(since[""]) || turn.EndedAt.Before(turn.StartedAt) || !turn.EndedAt.After(question.SettledAt) || now.Sub(turn.EndedAt) < afterStop {
			continue
		}
		question.SessionID = rec.ID
		w := worker{SessionRecord: rec, turn: turn, question: question, now: now}
		start, on := since[rec.ProjectID]
		w.publishes = on && rec.ProjectID != "" && turn.EndedAt.After(start) && question.SkippedAt.IsZero() && publishes(rec)
		w.heard = !quietOff[rec.ProjectID] && rec.ProjectID != "" && (orchestrated[rec.ProjectID] || listening[rec.ParentSessionID])
		if w.heard && rec.StartedByUser {
			if w.heard, err = c.followedUp(ctx, rec); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if !w.heard && !w.publishes {
			continue
		}
		if err := c.check(ctx, &w); err != nil {
			errs = append(errs, errors.Errorf("worker %s: %w", rec.ID, err))
		}
	}
	return errors.Join(errs...)
}

// scopes returns since when workers are asked, under an empty id, and since when each project's pull request
// setting is on. Turns that ended before are left alone, so neither an update nor the setting wakes old workers.
func (c *Checker) scopes(ctx context.Context, projects []domain.ProjectRecord, now time.Time) (map[domain.ProjectID]time.Time, error) {
	since, err := c.deps.Store.ListWorkerQuestionScopes(ctx)
	if err != nil {
		return nil, err
	}
	on := map[domain.ProjectID]bool{"": true}
	for i := range projects {
		if projects[i].Config.OpenPRWhenDone {
			on[domain.ProjectID(projects[i].ID)] = true
		}
	}
	for id := range on {
		if _, known := since[id]; !known {
			since[id] = now
			if err := c.deps.Store.StartWorkerQuestionScope(ctx, id, now); err != nil {
				return nil, err
			}
		}
	}
	for id := range since {
		if !on[id] {
			delete(since, id)
			if err := c.deps.Store.StopWorkerQuestionScope(ctx, id); err != nil {
				return nil, err
			}
		}
	}
	return since, nil
}

// followedUp reports an open follow-up of the orchestrator's on a worker the user started; nobody else waits for its reports.
func (c *Checker) followedUp(ctx context.Context, rec *domain.SessionRecord) (bool, error) {
	followUps, err := c.deps.Store.ListOrchestratorFollowUps(ctx, rec.ProjectID)
	if err != nil {
		return false, err
	}
	for i := range followUps {
		if f := &followUps[i]; f.Status == domain.FollowUpOpen && !f.ForUser() && f.TargetSessionID == rec.ID {
			return true, nil
		}
	}
	return false, nil
}

func stopped(rec *domain.SessionRecord) bool {
	return rec.Kind == domain.KindWorker && !rec.IsTerminated && !rec.IsTaskPreparation && !rec.ProvisionState.IsProvisioning() &&
		rec.Activity.State == domain.ActivityIdle
}

// publishes reports a worker that works in a checkout of its own and can open a pull request.
func publishes(rec *domain.SessionRecord) bool {
	return rec.RequestedOutput == "" && rec.Metadata.ImportSource == nil && (rec.CloudOrigin == nil || !rec.CloudOrigin.Walled)
}

type worker struct {
	*domain.SessionRecord
	turn     domain.WorkerTurn
	question domain.WorkerQuestion
	now      time.Time
	// heard is set when an orchestrator or parent session waits for the worker's reports.
	heard bool
	// publishes is set when the project asks the worker for a pull request.
	publishes bool
}

// userWroteAt is when the user last wrote to the worker, or zero.
func (w *worker) userWroteAt() time.Time {
	at := w.Metadata.LatestUserPromptAt
	if strings.HasPrefix(strings.TrimSpace(w.Metadata.LatestUserPrompt), messageLead) ||
		(!w.StartedByUser && (at.Sub(w.CreatedAt).Abs() < openingPrompt || at.Sub(w.FirstSignalAt).Abs() < openingPrompt)) {
		return time.Time{}
	}
	return at
}

// directedAt is when the user or another session last gave the worker something to do.
func (w *worker) directedAt() time.Time {
	at := w.userWroteAt()
	if w.Metadata.LatestInteractionAt.After(at) {
		return w.Metadata.LatestInteractionAt
	}
	return at
}

// started reports whether the worker's last turn came after a message of at, or that it had long enough to start one.
func (w *worker) started(at time.Time) bool {
	return !w.turn.StartedAt.Before(at) || w.now.Sub(at) >= unansweredAfter
}

func (c *Checker) check(ctx context.Context, w *worker) error {
	report, found, err := c.deps.Store.GetLatestReportBySession(ctx, w.ID)
	if err != nil {
		return err
	}
	directed := w.directedAt()
	if found && report.State == domain.ReportSilent {
		if !report.CreatedAt.Before(w.turn.StartedAt) || !directed.After(report.CreatedAt) {
			return c.settle(ctx, w)
		}
	}
	answers := found && (report.State == domain.ReportDone || report.State == domain.ReportWaiting || report.State.Blocking())
	replied := found && report.State.Blocking() && directed.After(report.CreatedAt) && !directed.After(w.turn.EndedAt)
	current := answers && !replied && !report.CreatedAt.Before(w.turn.StartedAt)
	asked := w.question.AskedAt
	if directed.After(asked) {
		w.question.Waits = 0
	}
	pending := !asked.IsZero() && !directed.After(asked) && (!answers || report.CreatedAt.Before(asked))
	if pending && !w.started(asked) {
		return nil
	}
	reminded := w.question.RemindedAt
	reminding := !reminded.IsZero() && w.question.NotifiedAt.IsZero() && answers && report.State == domain.ReportDone &&
		report.CreatedAt.Before(reminded) && !directed.After(reminded)
	switch {
	case current && report.State.Blocking():
		w.question.Waits = 0
		return c.settle(ctx, w)
	case current && report.State == domain.ReportWaiting:
		return c.waited(ctx, w, report)
	case current || reminding:
		w.question.Waits = 0
		return c.published(ctx, w)
	}
	if ended, err := c.endedEarly(ctx, w); err != nil || ended != "" {
		if err != nil || w.now.Sub(w.turn.EndedAt) < userGrace {
			return err
		}
		return c.tell(ctx, w, ended)
	}
	switch {
	case pending:
		return c.unanswered(ctx, w)
	case answers && report.State == domain.ReportWaiting && w.question.Waits >= maxWaits:
		return c.stillWaiting(ctx, w, report)
	case answers && report.State == domain.ReportWaiting:
		w.question.Waits++
	}
	return c.ask(ctx, w, "Your turn ended without a report, so it is not clear where you are.")
}

// endedEarly says how the worker's last turn was cut short, or nothing for a turn that ended by itself.
func (c *Checker) endedEarly(ctx context.Context, w *worker) (string, error) {
	ids := []domain.SessionID{w.ID}
	interrupted, err := c.deps.Store.ListInterruptedSessions(ctx, ids)
	if err != nil {
		return "", err
	}
	if interrupted[w.ID] {
		return "Its last turn was stopped before it finished, and it has not reported since.", nil
	}
	failures, err := c.deps.Store.ListFailedLatestTurns(ctx, ids)
	if err != nil {
		return "", err
	}
	if failure, failed := failures[w.ID]; failed {
		return "Its last turn failed, and it has not continued since: " + cmp.Or(excerpt(failure), "no error was given"), nil
	}
	return "", nil
}

// waited asks again once the wait the worker reported is over, and gives up after maxWaits questions.
func (c *Checker) waited(ctx context.Context, w *worker, report domain.ReportRecord) error {
	until := report.WaitingUntil()
	if until.IsZero() {
		until = report.CreatedAt.Add(undatedWait)
	}
	if w.now.Before(until) {
		return nil
	}
	if w.question.Waits >= maxWaits {
		return c.stillWaiting(ctx, w, report)
	}
	w.question.Waits++
	return c.ask(ctx, w, "You reported that you were waiting"+waitedOn(report)+"\nThat time is over.")
}

func (c *Checker) stillWaiting(ctx context.Context, w *worker, report domain.ReportRecord) error {
	return c.tell(ctx, w, "Still waiting"+waitedOn(report)+"\nPullCrew asked it again "+strconv.Itoa(maxWaits)+" times and will not ask any more. It was not stopped; decide what to do.")
}

func waitedOn(report domain.ReportRecord) string {
	if note := excerpt(report.Note); note != "" {
		return " on: " + note
	}
	return "."
}

func (c *Checker) ask(ctx context.Context, w *worker, why string) error {
	if w.now.Sub(w.userWroteAt()) < userGrace {
		return nil
	}
	work, err := c.unpublished(ctx, w)
	if err != nil {
		return err
	}
	if !w.heard && (len(work.Repos) == 0 || (work.Changes == w.question.Changes && w.question.Waits == 0)) {
		return c.settle(ctx, w)
	}
	if sent, err := c.send(ctx, w, question(why, work)); err != nil || !sent {
		return err
	}
	w.question.AskedAt = w.now
	if work.Changes != "" {
		w.question.Changes = work.Changes
	}
	return c.deps.Store.PutWorkerQuestion(ctx, w.question)
}

func (c *Checker) send(ctx context.Context, w *worker, message string) (bool, error) {
	sent, err := c.deps.Send(ctx, w.ID, messageLead+message)
	if sent && err != nil {
		c.deps.Logger.Warn("worker check may not have arrived", "session", w.ID, "err", err)
		err = nil
	}
	return sent, err
}

func (c *Checker) unpublished(ctx context.Context, w *worker) (domain.UnpublishedWork, error) {
	if !w.publishes {
		return domain.UnpublishedWork{}, nil
	}
	return c.deps.Unpublished(ctx, w.ID)
}

func (c *Checker) unanswered(ctx context.Context, w *worker) error {
	note := "Stopped without a report, and did not report when PullCrew asked whether it is done, stuck or waiting."
	if said := excerpt(w.Metadata.LatestAssistantUpdate); said != "" {
		note += "\nIts last message: " + said
	}
	return c.tell(ctx, w, note)
}

// tell hands the worker to the session that waits for it, or, when none does, tells the user about unpublished work.
func (c *Checker) tell(ctx context.Context, w *worker, note string) error {
	asked := w.question.AskedAt
	w.question.AskedAt, w.question.Waits = time.Time{}, 0
	if w.heard {
		if err := c.deps.Tell(ctx, *w.SessionRecord, note); err != nil {
			return err
		}
		return c.settle(ctx, w)
	}
	work, err := c.unpublished(ctx, w)
	if err != nil {
		return err
	}
	if len(work.Repos) == 0 {
		return c.settle(ctx, w)
	}
	return c.notify(ctx, w, work, asked)
}

// published checks that a done worker opened its pull request: it is reminded once, then the user is told.
func (c *Checker) published(ctx context.Context, w *worker) error {
	if !w.publishes {
		return c.settle(ctx, w)
	}
	if w.now.Sub(w.turn.EndedAt) < afterDone {
		return nil
	}
	q := &w.question
	waiting := !q.RemindedAt.IsZero() && q.NotifiedAt.IsZero()
	if waiting && !w.started(q.RemindedAt) {
		return nil
	}
	work, err := c.unpublished(ctx, w)
	if err != nil {
		return err
	}
	switch {
	case len(work.Repos) == 0:
		q.RemindedAt, q.NotifiedAt = time.Time{}, time.Time{}
		return c.settle(ctx, w)
	case waiting:
		return c.notify(ctx, w, work, q.RemindedAt)
	case !q.NotifiedAt.IsZero() && work.Changes == q.Changes:
		return c.settle(ctx, w)
	}
	if sent, err := c.send(ctx, w, reminder(work)); err != nil || !sent {
		return err
	}
	q.RemindedAt, q.NotifiedAt, q.Changes = w.now, time.Time{}, work.Changes
	return c.deps.Store.PutWorkerQuestion(ctx, *q)
}

func (c *Checker) notify(ctx context.Context, w *worker, work domain.UnpublishedWork, askedAt time.Time) error {
	if err := c.deps.Notify(ctx, missingNotification(w, work, askedAt)); err != nil {
		return err
	}
	w.question.NotifiedAt, w.question.Changes = w.now, work.Changes
	return c.settle(ctx, w)
}

func (c *Checker) settle(ctx context.Context, w *worker) error {
	w.question.SettledAt = w.turn.EndedAt
	return c.deps.Store.PutWorkerQuestion(ctx, w.question)
}

func namedRepos(work domain.UnpublishedWork) string {
	return strings.TrimSpace(strings.Join(work.Repos, ", "))
}

func question(why string, work domain.UnpublishedWork) string {
	publish := ""
	if len(work.Repos) > 0 {
		publish = " This project asks for a pull request (on GitLab, a merge request) when a task is done, and your changes have none: commit, push and " + openIn(work) + " first. If you were told not to open one, run `ao session skip-pr` instead."
	}
	return why + " If you can continue now, continue. Otherwise send exactly one report:\n\n" +
		"- Done: `ao report --done --note \"<what you did and checked>\"`." + publish + "\n" +
		"- Stuck, or you need a decision: `ao report --stuck --note \"<what stops you>\"`.\n" +
		"- Waiting for something that is still running, such as CI or a background task: `ao report --waiting --for 20m --note \"<what you wait for>\"`, with your own estimate. You are asked again when that time is over."
}

func openIn(work domain.UnpublishedWork) string {
	if repos := namedRepos(work); repos != "" {
		return "open one in each repository you changed (" + repos + ")"
	}
	return "open it"
}

func reminder(work domain.UnpublishedWork) string {
	return "You reported this task as done, but your changes have no pull request. This project asks for one when a task is done (on GitLab, a merge request).\n\n" +
		"- Commit, push and " + openIn(work) + " now.\n" +
		"- If it is already open, attach it with `ao session claim-pr <url> --no-takeover`.\n" +
		"- If you were told not to open one, or these changes are not meant to be published, run `ao session skip-pr`."
}

func missingNotification(w *worker, work domain.UnpublishedWork, askedAt time.Time) ports.NotificationIntent {
	body := "It changed code"
	if repos := namedRepos(work); repos != "" {
		body += " in " + repos
	}
	body += " and was asked about it, but there is still no pull request."
	if said := excerpt(w.Metadata.LatestAssistantUpdate); said != "" {
		body += "\n\nIts last message: " + said
	}
	return ports.NotificationIntent{
		Type: domain.NotificationPullRequestMissing, SessionID: w.ID, ProjectID: w.ProjectID, SessionDisplayName: w.DisplayName, CreatedAt: w.now,
		SourceKey: "pull_request_missing:" + string(w.ID) + ":" + strconv.FormatInt(max(askedAt.UnixNano(), w.turn.EndedAt.UnixNano()), 36),
		Title:     cmp.Or(strings.TrimSpace(w.DisplayName), string(w.ID)) + " stopped without a pull request",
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
