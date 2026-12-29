package review

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
)

const (
	// DefaultRoundInterval is how often rounds are checked when nothing asks
	// for it sooner.
	DefaultRoundInterval = 5 * time.Second

	rateLimitPause     = 10 * time.Minute
	reviewObserveGrace = 3 * time.Minute
	reviewerBusyDelay  = 10 * time.Second
	installActiveDelay = 30 * time.Second
	containerStartWait = 20 * time.Second
	cancelRunTimeout   = time.Minute

	skipInQueue        = "waiting_in_queue"
	skipFailedInRound  = "failed_not_retryable"
	defaultReviewerRef = "default"
)

// RoundStore persists review rounds and the facts their queue depends on.
type RoundStore interface {
	SaveReviewRound(ctx context.Context, round domain.ReviewRound) error
	ListUndeliveredReviewRounds(ctx context.Context) ([]domain.ReviewRound, error)
	ListReviewRoundsBySession(ctx context.Context, id domain.SessionID) ([]domain.ReviewRound, error)
	ListHeldFeedback(ctx context.Context, id domain.SessionID) ([]domain.HeldNudge, error)
	ListActiveReviewers(ctx context.Context, id domain.ProjectID) ([]domain.WorkerReviewer, error)
	LatestReviewRateLimit(ctx context.Context, harness domain.ReviewerHarness) (time.Time, bool, error)
	ListReviewRunsBySession(ctx context.Context, id domain.SessionID) ([]domain.ReviewRun, error)
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ClearReviewRunNotice(ctx context.Context, id string) (bool, error)
}

// RoundFeedback sends a worker what its ended rounds held back.
type RoundFeedback interface {
	DeliverRoundFeedback(ctx context.Context, id domain.SessionID) error
}

// WithRounds queues reviews in rounds under each project's reviewer limit.
func WithRounds(store RoundStore, feedback RoundFeedback) Option {
	return func(s *Service) {
		s.rounds = &rounds{
			store:       store,
			feedback:    feedback,
			settleDelay: DefaultRoundInterval,
			starting:    map[domain.WorkerReviewer]domain.ProjectID{},
			observed:    map[string]time.Time{},
			pausedUntil: map[domain.ReviewerHarness]time.Time{},
			kick:        make(chan struct{}, 1),
		}
	}
}

type rounds struct {
	store    RoundStore
	feedback RoundFeedback
	kick     chan struct{}
	launches sync.WaitGroup
	// settleDelay lets the comments of a posted review join the batch after
	// the review itself was seen.
	settleDelay time.Duration

	// mu guards every read-change-write of a round, and the fields below.
	mu          sync.Mutex
	frozen      bool
	starting    map[domain.WorkerReviewer]domain.ProjectID
	observed    map[string]time.Time
	pausedUntil map[domain.ReviewerHarness]time.Time
}

type reviewLaunch struct {
	reviewer domain.WorkerReviewer
	entries  []string
	opts     reviewcore.TriggerOptions
}

func (r *rounds) wake() {
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// StartRounds rechecks the pull requests of unfinished rounds, then keeps every
// round moving until ctx ends.
func (s *Service) StartRounds(ctx context.Context, interval time.Duration) <-chan struct{} {
	done := make(chan struct{})
	if s.rounds == nil {
		close(done)
		return done
	}
	go func() {
		defer close(done)
		defer s.rounds.launches.Wait()
		s.refreshRoundPRs(ctx)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			if err := s.AdvanceRounds(ctx); err != nil && ctx.Err() == nil {
				slog.Default().WarnContext(ctx, "review rounds: advance failed", "err", err)
			}
			s.settleLocalReviews(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-s.rounds.kick:
			}
		}
	}()
	return done
}

// FreezeRounds stops rounds from changing, so reviews stopped by a quit are
// settled by the next daemon instead of being retried by this one.
func (s *Service) FreezeRounds() {
	if s.rounds == nil {
		return
	}
	s.rounds.mu.Lock()
	defer s.rounds.mu.Unlock()
	s.rounds.frozen = true
}

func (s *Service) refreshRoundPRs(ctx context.Context) {
	if s.prRefresher == nil {
		return
	}
	undelivered, err := s.rounds.store.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		slog.Default().WarnContext(ctx, "review rounds: list rounds to restore", "err", err)
		return
	}
	for _, round := range undelivered {
		if domain.IsLocalReview(round.PRURL) {
			continue
		}
		refreshCtx, cancel := context.WithTimeout(ctx, prRefreshTimeout)
		if err := s.prRefresher.RefreshPR(refreshCtx, round.SessionID, round.PRURL); err != nil {
			slog.Default().WarnContext(ctx, "review rounds: refresh PR failed; using stored facts", "session", round.SessionID, "err", err)
		}
		cancel()
	}
}

// AdvanceRounds settles finished reviews, ends rounds, starts waiting reviews
// that have a place and hands ended rounds to feedback delivery.
func (s *Service) AdvanceRounds(ctx context.Context) error {
	r := s.rounds
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.frozen {
		r.mu.Unlock()
		return nil
	}
	undelivered, err := r.store.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		r.mu.Unlock()
		return err
	}
	var errs []error
	for i := range undelivered {
		if undelivered[i].Status == domain.ReviewRoundOpen {
			if err := s.advanceRound(ctx, &undelivered[i]); err != nil {
				errs = append(errs, err)
			}
		}
	}
	launches, err := s.claimLaunches(ctx, undelivered)
	r.mu.Unlock()
	errs = append(errs, err)
	for _, launch := range launches {
		r.launches.Go(func() { _, _ = s.runLaunch(ctx, launch) })
	}
	errs = append(errs, s.deliverEndedRounds(ctx, undelivered))
	return errors.Join(errs...)
}

func (s *Service) deliverEndedRounds(ctx context.Context, undelivered []domain.ReviewRound) error {
	holding := map[domain.SessionID]bool{}
	for _, round := range undelivered {
		holding[round.SessionID] = holding[round.SessionID] || round.Status == domain.ReviewRoundOpen
	}
	var errs []error
	for id, open := range holding {
		if !open && s.rounds.feedback != nil {
			errs = append(errs, s.rounds.feedback.DeliverRoundFeedback(ctx, id))
		}
	}
	return errors.Join(errs...)
}

// advanceRound brings one open round up to date with its worker, pull request
// and runs, and ends it when nothing is left to wait for. Caller holds mu.
func (s *Service) advanceRound(ctx context.Context, round *domain.ReviewRound) error {
	before := cloneRound(*round)
	now := s.clock()
	worker, found, err := s.store.GetSession(ctx, round.SessionID)
	if err != nil {
		return err
	}
	pr, tracked, err := s.trackedPR(ctx, round.SessionID, round.PRURL)
	if err != nil {
		return err
	}
	if !found || worker.IsTerminated || !tracked || pr.Merged || pr.Closed {
		for i := range round.Reviewers {
			if round.Reviewers[i].Status.Pending() {
				endReviewer(&round.Reviewers[i], domain.RoundReviewerCancelled, now)
				round.Reviewers[i].Detail = "The worker or its pull request was closed"
			}
		}
		endRound(round, now)
		return s.rounds.store.SaveReviewRound(ctx, *round)
	}
	for i := range round.Reviewers {
		entry := &round.Reviewers[i]
		if err := s.settleReviewer(ctx, entry, now); err != nil {
			return err
		}
		if entry.Status == domain.RoundReviewerWaiting {
			entry.TargetSHA = pr.HeadSHA
		}
	}
	for i := range round.Plugins {
		if round.Plugins[i].Status == domain.RoundPluginRunning {
			round.Plugins[i].TargetSHA = pr.HeadSHA
		}
	}
	if !s.awaitsAutomatic(worker, pr) || abandonedByPlugins(*round) {
		round.TargetSHA = pr.HeadSHA
	}
	settled, err := s.roundSettled(ctx, *round, pr, now)
	if err != nil {
		return err
	}
	if settled {
		endRound(round, now)
	}
	if roundsEqual(before, *round) {
		return nil
	}
	if err := s.rounds.store.SaveReviewRound(ctx, *round); err != nil {
		return err
	}
	if settled {
		s.notifyIncompleteRound(ctx, *round, worker, pr)
	}
	return nil
}

func (s *Service) awaitsAutomatic(worker domain.SessionRecord, pr domain.PullRequest) bool {
	return worker.AutoReviewEnabled && worker.Kind == domain.KindWorker && worker.Activity.State != domain.ActivityExited && !pr.Draft
}

// abandonedByPlugins reports whether a round only plugins opened has nothing left
// to wait for before any automatic reviewer joined it.
func abandonedByPlugins(round domain.ReviewRound) bool {
	return round.TargetSHA == "" && len(round.Reviewers) == 0 && !slices.ContainsFunc(round.Plugins, func(plugin domain.RoundPlugin) bool {
		return plugin.Status != domain.RoundPluginCancelled
	})
}

func (s *Service) roundSettled(ctx context.Context, round domain.ReviewRound, pr domain.PullRequest, now time.Time) (bool, error) {
	if round.TargetSHA != pr.HeadSHA {
		return false, nil
	}
	for _, entry := range round.Reviewers {
		if entry.Status.Pending() {
			return false, nil
		}
	}
	if slices.ContainsFunc(round.Plugins, func(plugin domain.RoundPlugin) bool { return plugin.Status == domain.RoundPluginRunning }) {
		return false, nil
	}
	for _, entry := range round.Reviewers {
		if entry.Status != domain.RoundReviewerChangesRequested && entry.Status != domain.RoundReviewerApproved {
			continue
		}
		seen, err := s.postedReviewSeen(ctx, entry.RunID, now)
		if err != nil || !seen {
			return false, err
		}
	}
	return true, nil
}

// postedReviewSeen reports whether the comments of a review posted to the
// provider had time to reach the round's batch.
func (s *Service) postedReviewSeen(ctx context.Context, runID string, now time.Time) (bool, error) {
	run, ok, err := s.store.GetReviewRun(ctx, runID)
	if err != nil || !ok || (run.GithubReviewID == "" && !run.AwaitsPublication()) {
		return true, err
	}
	if run.EndedAt == nil || !now.Before(run.EndedAt.Add(reviewObserveGrace)) {
		return true, nil
	}
	if run.AwaitsPublication() {
		return false, nil
	}
	if at, ok := s.rounds.observed[runID]; ok {
		return !now.Before(at.Add(s.rounds.settleDelay)), nil
	}
	reviews, err := s.store.ListPRReviews(ctx, run.PRURL)
	if err != nil {
		return false, err
	}
	for _, review := range reviews {
		if review.ID == run.GithubReviewID || strings.HasSuffix(review.URL, "#pullrequestreview-"+run.GithubReviewID) {
			s.rounds.observed[runID] = now
			return s.rounds.settleDelay <= 0, nil
		}
	}
	return false, nil
}

// settleReviewer applies what became of a reviewer's run. Caller holds mu.
func (s *Service) settleReviewer(ctx context.Context, entry *domain.RoundReviewer, now time.Time) error {
	if entry.Status != domain.RoundReviewerRunning {
		return nil
	}
	if entry.RunID == "" {
		if _, starting := s.rounds.starting[entryReviewer(*entry)]; !starting {
			requeue(entry, nil)
		}
		return nil
	}
	run, ok, err := s.store.GetReviewRun(ctx, entry.RunID)
	if err != nil {
		return err
	}
	if !ok {
		requeue(entry, nil)
		return nil
	}
	s.applyRun(entry, run, now)
	return s.clearRetriedNotice(ctx, *entry, run)
}

// clearRetriedNotice withdraws the "review done" message of an attempt that is
// tried again, so its requester hears only how the review ends.
func (s *Service) clearRetriedNotice(ctx context.Context, entry domain.RoundReviewer, run domain.ReviewRun) error {
	if entry.Status != domain.RoundReviewerWaiting || run.RequesterSessionID == "" {
		return nil
	}
	_, err := s.rounds.store.ClearReviewRunNotice(ctx, run.ID)
	return err
}

func (s *Service) applyRun(entry *domain.RoundReviewer, run domain.ReviewRun, now time.Time) {
	if run.EndedAt != nil {
		now = *run.EndedAt
	}
	switch run.Status {
	case domain.ReviewRunCompleted:
		entry.Reason, entry.Detail = "", ""
		if run.Verdict == domain.VerdictChangesRequested {
			endReviewer(entry, domain.RoundReviewerChangesRequested, now)
		} else {
			endReviewer(entry, domain.RoundReviewerApproved, now)
		}
	case domain.ReviewRunFailed:
		if run.FailureReason == domain.ReviewFailureDaemonRestarted {
			requeue(entry, nil)
			return
		}
		detail := entry.Detail
		if entry.Reason != "" || detail == "" {
			detail = failureText(run.FailureReason, run.Harness)
		}
		if run.FailureReason == domain.ReviewFailureTestEnvironmentFailed {
			detail, _, _ = strings.Cut(run.Body, "\n")
		}
		failReviewer(entry, run.FailureReason, detail, now)
	case domain.ReviewRunCancelled:
		if run.CancelledBy == domain.ReviewCancelledByUser {
			endReviewer(entry, domain.RoundReviewerSkipped, now)
			return
		}
		entry.Detail = "PullCrew was closed while it was reviewing"
		endReviewer(entry, domain.RoundReviewerCancelled, now)
	case domain.ReviewRunSuperseded:
		endReviewer(entry, domain.RoundReviewerCancelled, now)
	}
}

func requeue(entry *domain.RoundReviewer, retryAt *time.Time) {
	entry.Status, entry.RunID, entry.StartedAt, entry.RetryAt = domain.RoundReviewerWaiting, "", nil, retryAt
}

func endReviewer(entry *domain.RoundReviewer, status domain.RoundReviewerStatus, at time.Time) {
	entry.Status, entry.EndedAt, entry.RetryAt = status, &at, nil
}

func endRound(round *domain.ReviewRound, at time.Time) {
	round.Status, round.EndedAt = domain.ReviewRoundEnded, &at
}

// failReviewer gives a failed reviewer its one retry, or ends it. It keeps its
// place in the queue.
func failReviewer(entry *domain.RoundReviewer, reason domain.ReviewFailureReason, detail string, at time.Time) {
	entry.Reason, entry.Detail = reason, detail
	if entry.Retries >= domain.MaxRoundReviewerRetries || !reason.AutoRetryable() {
		endReviewer(entry, domain.RoundReviewerFailed, at)
		return
	}
	entry.Retries++
	var retryAt *time.Time
	if reason == domain.ReviewFailureRateLimited {
		later := at.Add(rateLimitPause)
		retryAt = &later
	}
	requeue(entry, retryAt)
}

func failureText(reason domain.ReviewFailureReason, harness domain.ReviewerHarness) string {
	agent := string(harness)
	if agent == "" {
		agent = "The agent"
	}
	switch reason {
	case domain.ReviewFailurePreflightFailed:
		return fmt.Sprintf("%s is missing, signed out or not ready. Install it or sign in, then retry", agent)
	case domain.ReviewFailureLaunchFailed, domain.ReviewFailureNeverStarted, domain.ReviewFailureExitedDuringLaunch:
		return agent + " did not start"
	case domain.ReviewFailureTurnEndedWithoutSubmit:
		return agent + " stopped without submitting a review"
	case domain.ReviewFailureProcessExited:
		return agent + " crashed"
	case domain.ReviewFailureTimedOut:
		return agent + " ran out of time"
	case domain.ReviewFailureRateLimited:
		return agent + " reached its usage limit"
	case domain.ReviewFailureCancelUnconfirmed:
		return agent + " did not confirm that it stopped"
	default:
		return agent + " failed"
	}
}

func entryReviewer(entry domain.RoundReviewer) domain.WorkerReviewer {
	return domain.WorkerReviewer{SessionID: entry.SessionID, ReviewerKey: entry.Key()}
}

func cloneRound(round domain.ReviewRound) domain.ReviewRound {
	round.Reviewers, round.Plugins = slices.Clone(round.Reviewers), slices.Clone(round.Plugins)
	return round
}

func roundsEqual(a, b domain.ReviewRound) bool {
	return a.Status == b.Status && a.TargetSHA == b.TargetSHA && slices.Equal(a.Reviewers, b.Reviewers) && slices.Equal(a.Plugins, b.Plugins)
}

func (s *Service) trackedPR(ctx context.Context, id domain.SessionID, prURL string) (domain.PullRequest, bool, error) {
	prs, err := s.store.ListPRsBySession(ctx, id)
	if err != nil {
		return domain.PullRequest{}, false, err
	}
	for _, pr := range prs {
		if pr.URL == prURL {
			return pr, true, nil
		}
	}
	return domain.PullRequest{}, false, nil
}

// claimLaunches takes a place for every waiting review that may start now,
// oldest first, and saves it as running. Caller holds mu.
func (s *Service) claimLaunches(ctx context.Context, undelivered []domain.ReviewRound) ([]reviewLaunch, error) {
	r := s.rounds
	now := s.clock()
	type waitingEntry struct{ round, entry int }
	var queue []waitingEntry
	for i, round := range undelivered {
		if round.Status != domain.ReviewRoundOpen {
			continue
		}
		for j, entry := range round.Reviewers {
			if entry.Status == domain.RoundReviewerWaiting {
				queue = append(queue, waitingEntry{i, j})
			}
		}
	}
	slices.SortStableFunc(queue, func(a, b waitingEntry) int {
		return undelivered[a.round].Reviewers[a.entry].QueuedAt.Compare(undelivered[b.round].Reviewers[b.entry].QueuedAt)
	})
	busy := map[domain.ProjectID]map[domain.WorkerReviewer]bool{}
	changed := map[int]bool{}
	var launches []reviewLaunch
	var errs []error
	for _, at := range queue {
		round := &undelivered[at.round]
		entry := &round.Reviewers[at.entry]
		if entry.RetryAt != nil && now.Before(*entry.RetryAt) {
			continue
		}
		opts, cancelled, err := s.launchOptions(ctx, *round, *entry)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if cancelled != "" {
			endReviewer(entry, domain.RoundReviewerCancelled, now)
			entry.Detail = cancelled
			changed[at.round] = true
			continue
		}
		if opts.Profile != nil {
			entry.Name, entry.Harness = opts.Profile.Name, opts.Profile.Harness
		}
		reviewer := entryReviewer(*entry)
		if i := slices.IndexFunc(launches, func(l reviewLaunch) bool { return l.reviewer == reviewer }); i >= 0 {
			if sameLaunch(launches[i].opts, opts) {
				launches[i].opts.PRURLs = append(launches[i].opts.PRURLs, round.PRURL)
				launches[i].entries = append(launches[i].entries, entry.ID)
				startReviewer(entry, now)
				changed[at.round] = true
			}
			continue
		}
		paused, err := s.agentPausedUntil(ctx, entry.Harness)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if now.Before(paused) {
			entry.RetryAt = &paused
			changed[at.round] = true
			continue
		}
		if busy[round.ProjectID] == nil {
			if busy[round.ProjectID], err = s.busyReviewers(ctx, round.ProjectID); err != nil {
				errs = append(errs, err)
				continue
			}
		}
		if busy[round.ProjectID][reviewer] {
			continue
		}
		limit, err := s.reviewerLimit(ctx, round.ProjectID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if limit > 0 && len(busy[round.ProjectID]) >= limit {
			continue
		}
		busy[round.ProjectID][reviewer] = true
		launches = append(launches, reviewLaunch{reviewer: reviewer, entries: []string{entry.ID}, opts: opts})
		startReviewer(entry, now)
		changed[at.round] = true
	}
	failed := map[string]bool{}
	for i := range changed {
		if err := r.store.SaveReviewRound(ctx, undelivered[i]); err != nil {
			errs = append(errs, err)
			for _, entry := range undelivered[i].Reviewers {
				failed[entry.ID] = true
			}
		}
	}
	launches = slices.DeleteFunc(launches, func(l reviewLaunch) bool {
		return slices.ContainsFunc(l.entries, func(id string) bool { return failed[id] })
	})
	for _, launch := range launches {
		r.starting[launch.reviewer] = projectOf(undelivered, launch.reviewer.SessionID)
	}
	return launches, errors.Join(errs...)
}

func startReviewer(entry *domain.RoundReviewer, now time.Time) {
	entry.Status, entry.RunID, entry.StartedAt, entry.EndedAt, entry.RetryAt = domain.RoundReviewerRunning, "", &now, nil, nil
}

func projectOf(all []domain.ReviewRound, id domain.SessionID) domain.ProjectID {
	for _, round := range all {
		if round.SessionID == id {
			return round.ProjectID
		}
	}
	return ""
}

func sameLaunch(a, b reviewcore.TriggerOptions) bool {
	return a.Source == b.Source && a.Harness == b.Harness && a.Config == b.Config &&
		a.InterfaceMode == b.InterfaceMode && a.RequesterSessionID == b.RequesterSessionID
}

// launchOptions rebuilds a waiting review's trigger from today's settings. A
// non-empty reason means the review is no longer wanted.
func (s *Service) launchOptions(ctx context.Context, round domain.ReviewRound, entry domain.RoundReviewer) (opts reviewcore.TriggerOptions, cancelled string, err error) {
	opts = reviewcore.TriggerOptions{
		Queued: true, PRURLs: []string{round.PRURL}, Source: entry.TriggerSource,
		Harness: entry.Request.Harness, Config: entry.Request.Config, InterfaceMode: entry.Request.InterfaceMode,
		RequesterSessionID: entry.Request.RequesterSessionID,
	}
	if entry.TriggerSource == domain.ReviewTriggerAuto {
		worker, ok, err := s.store.GetSession(ctx, round.SessionID)
		if err != nil {
			return opts, "", err
		}
		if !ok || !worker.AutoReviewEnabled {
			return opts, "Automatic review was turned off", nil
		}
	}
	if entry.ProfileID == "" {
		return opts, "", nil
	}
	if s.customReviewers == nil {
		return opts, "The reviewer was deleted", nil
	}
	profile, ok, err := s.customReviewers.Resolve(ctx, round.ProjectID, entry.ProfileID)
	if err != nil {
		return opts, "", err
	}
	if !ok {
		return opts, "The reviewer was deleted or turned off", nil
	}
	opts.Profile, opts.Harness, opts.Config = &profile, profile.Harness, profile.AgentConfig
	return opts, "", nil
}

func (s *Service) busyReviewers(ctx context.Context, project domain.ProjectID) (map[domain.WorkerReviewer]bool, error) {
	busy := map[domain.WorkerReviewer]bool{}
	for reviewer, owner := range s.rounds.starting {
		if owner == project {
			busy[reviewer] = true
		}
	}
	if project == "" {
		return busy, nil
	}
	active, err := s.rounds.store.ListActiveReviewers(ctx, project)
	if err != nil {
		return nil, err
	}
	for _, reviewer := range active {
		busy[reviewer] = true
	}
	return busy, nil
}

func (s *Service) reviewerLimit(ctx context.Context, project domain.ProjectID) (int, error) {
	if project == "" {
		return 0, nil
	}
	record, ok, err := s.rounds.store.GetProject(ctx, string(project))
	if err != nil || !ok {
		return 0, err
	}
	return record.Config.MaxReviewers, nil
}

func (s *Service) agentPausedUntil(ctx context.Context, harness domain.ReviewerHarness) (time.Time, error) {
	until := s.rounds.pausedUntil[harness]
	at, ok, err := s.rounds.store.LatestReviewRateLimit(ctx, harness)
	if err != nil {
		return time.Time{}, err
	}
	if ok && at.Add(rateLimitPause).After(until) {
		until = at.Add(rateLimitPause)
	}
	return until, nil
}

// runLaunch starts one claimed review and records how that went.
func (s *Service) runLaunch(ctx context.Context, launch reviewLaunch) (reviewcore.TriggerResult, error) {
	id := launch.reviewer.SessionID
	earlier, err := s.rounds.store.ListReviewRunsBySession(ctx, id)
	var result reviewcore.TriggerResult
	if err == nil {
		result, err = s.triggerWithOptions(ctx, id, launch.opts)
	}
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelRunTimeout)
	defer cancel()
	if settleErr := s.recordLaunch(settleCtx, launch, earlier, result, err); settleErr != nil {
		slog.Default().WarnContext(ctx, "review rounds: record a started review", "session", id, "err", settleErr)
	}
	s.rounds.wake()
	return result, err
}

func (s *Service) recordLaunch(ctx context.Context, launch reviewLaunch, earlier []domain.ReviewRun, result reviewcore.TriggerResult, launchErr error) error {
	r := s.rounds
	id := launch.reviewer.SessionID
	runs, listErr := r.store.ListReviewRunsBySession(ctx, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.starting, launch.reviewer)
	if listErr != nil {
		return listErr
	}
	if errors.Is(launchErr, ports.ErrChatUsageLimited) {
		r.pausedUntil[launch.reviewer.Harness] = s.clock().Add(rateLimitPause)
	}
	if r.frozen && launchErr != nil {
		return nil
	}
	all, err := r.store.ListReviewRoundsBySession(ctx, id)
	if err != nil {
		return err
	}
	var orphaned []string
	for i := range all {
		round := &all[i]
		changed := false
		for j := range round.Reviewers {
			entry := &round.Reviewers[j]
			if !slices.Contains(launch.entries, entry.ID) {
				continue
			}
			run, started := launchedRun(runs, earlier, *entry, launchErr == nil && result.SkipReason == "")
			if entry.Status != domain.RoundReviewerRunning || round.Status != domain.ReviewRoundOpen {
				if started && run.Status.IsActive() {
					orphaned = append(orphaned, run.ID)
				}
				continue
			}
			s.settleLaunch(entry, run, started, result, launchErr)
			if err := s.clearRetriedNotice(ctx, *entry, run); err != nil {
				return err
			}
			changed = true
		}
		if changed {
			if err := r.store.SaveReviewRound(ctx, *round); err != nil {
				return err
			}
		}
	}
	s.cancelRunsLater(ctx, id, orphaned)
	return nil
}

// launchedRun finds the run a launch made for entry. reused also accepts a pass
// that was already running on the same commit.
func launchedRun(runs, earlier []domain.ReviewRun, entry domain.RoundReviewer, reused bool) (domain.ReviewRun, bool) {
	var newest domain.ReviewRun
	for _, run := range runs {
		if run.PRURL != entry.PRURL || run.ProfileID != entry.ProfileID {
			continue
		}
		existed := slices.ContainsFunc(earlier, func(old domain.ReviewRun) bool { return old.ID == run.ID })
		joined := reused && run.Status.IsActive() && run.TargetSHA == entry.TargetSHA && run.Harness == entry.Harness
		if existed && !joined {
			continue
		}
		if newest.ID == "" || run.CreatedAt.After(newest.CreatedAt) {
			newest = run
		}
	}
	return newest, newest.ID != ""
}

func (s *Service) settleLaunch(entry *domain.RoundReviewer, run domain.ReviewRun, started bool, result reviewcore.TriggerResult, launchErr error) {
	now := s.clock()
	later := func(delay time.Duration) *time.Time {
		at := now.Add(delay)
		return &at
	}
	switch {
	case errors.Is(launchErr, context.Canceled):
		requeue(entry, nil)
	case errors.Is(launchErr, reviewcore.ErrHarnessInstallActive):
		requeue(entry, later(installActiveDelay))
	case errors.Is(launchErr, ports.ErrDockerUnavailable), errors.Is(launchErr, ports.ErrDockerDiskFull):
		requeue(entry, later(installActiveDelay))
		entry.Detail = oneLineError(launchErr)
	case errors.Is(launchErr, ports.ErrChatUsageLimited):
		failReviewer(entry, domain.ReviewFailureRateLimited, failureText(domain.ReviewFailureRateLimited, entry.Harness), now)
	case started:
		entry.RunID, entry.Harness, entry.TargetSHA = run.ID, run.Harness, run.TargetSHA
		entry.Reason, entry.Detail = "", ""
		if launchErr != nil && run.FailureReason == domain.ReviewFailurePreflightFailed {
			entry.Detail = failureText(run.FailureReason, run.Harness) + ": " + oneLineError(launchErr)
		}
		s.applyRun(entry, run, now)
	case errors.Is(launchErr, ErrReviewAlreadyRunning):
		requeue(entry, later(reviewerBusyDelay))
	case launchErr != nil:
		failReviewer(entry, domain.ReviewFailureLaunchFailed, oneLineError(launchErr), now)
	case result.SkipReason == "workspace_checkout_unavailable":
		failReviewer(entry, domain.ReviewFailureLaunchFailed, "The pull request's branch could not be checked out for the reviewer", now)
		if entry.Status == domain.RoundReviewerWaiting {
			entry.RetryAt = later(installActiveDelay)
		}
	default:
		if slices.ContainsFunc(result.Reviews, func(state reviewcore.PRReviewState) bool {
			return state.PRURL == entry.PRURL && state.Status == reviewcore.ReviewStateIneligible
		}) {
			entry.Detail = "The pull request is a draft or can't be reviewed"
			endReviewer(entry, domain.RoundReviewerCancelled, now)
			return
		}
		requeue(entry, later(reviewerBusyDelay))
	}
}

func oneLineError(err error) string {
	text := []rune(strings.Join(strings.Fields(domain.SanitizeControlChars(err.Error())), " "))
	if len(text) > 300 {
		return string(text[:300]) + "…"
	}
	return string(text)
}

func (s *Service) cancelRunsLater(ctx context.Context, id domain.SessionID, runIDs []string) {
	if len(runIDs) == 0 {
		return
	}
	s.rounds.launches.Go(func() {
		cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cancelRunTimeout)
		defer cancel()
		cancelled, err := s.engine.CancelRuns(cancelCtx, id, runIDs)
		if err != nil {
			slog.Default().WarnContext(cancelCtx, "review rounds: stop a skipped review", "session", id, "err", err)
			return
		}
		s.notifyReviewDone(cancelCtx, cancelled.CancelledRuns)
	})
}

// requestReview puts what a trigger would review into the worker's rounds and
// starts it when it has a place.
func (s *Service) requestReview(ctx context.Context, workerID domain.SessionID, opts reviewcore.TriggerOptions) (reviewcore.TriggerResult, error) {
	if s.rounds == nil {
		return s.triggerWithOptions(ctx, workerID, opts)
	}
	planOpts := opts
	planOpts.PlanOnly = true
	planned, err := s.engineTrigger(ctx, workerID, planOpts)
	if err == nil && opts.Source == domain.ReviewTriggerAuto && (planned.Plan == nil || len(planned.Plan.Due) == 0) {
		return planned, nil
	}
	if err != nil || planned.Plan == nil || len(planned.Plan.Due) == 0 || planned.Plan.Restarts {
		return s.triggerWithOptions(ctx, workerID, opts)
	}
	plan := *planned.Plan
	planned.Plan = nil

	entries, launches, err := s.queueReviews(ctx, workerID, opts, plan)
	if err != nil {
		return reviewcore.TriggerResult{}, err
	}
	if len(entries) == 0 {
		planned.SkipReason = skipFailedInRound
		return planned, nil
	}
	result, started := planned, false
	var launchErr error
	for _, launch := range launches {
		if slices.ContainsFunc(launch.entries, func(id string) bool { return slices.Contains(entries, id) }) {
			if s.engine != nil && s.engine.UsesContainer(ctx, workerID) {
				result, started, launchErr = s.runContainerLaunch(ctx, launch)
				continue
			}
			result, launchErr = s.runLaunch(ctx, launch)
			started = true
			continue
		}
		s.rounds.launches.Go(func() { _, _ = s.runLaunch(context.WithoutCancel(ctx), launch) })
	}
	all, err := s.rounds.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return result, errors.Join(launchErr, err)
	}
	waiting := false
	for _, round := range all {
		for _, entry := range round.Reviewers {
			starting := entry.Status == domain.RoundReviewerRunning && entry.RunID == "" && launchErr == nil && !started
			waiting = waiting || (slices.Contains(entries, entry.ID) && (entry.Status == domain.RoundReviewerWaiting || starting))
		}
	}
	if launchErr != nil && !waiting {
		return result, launchErr
	}
	if launchErr != nil || !started {
		result = planned
	}
	result.Queued = waiting
	if waiting && !result.Created && opts.Source == domain.ReviewTriggerAuto {
		result.SkipReason = skipInQueue
	} else if waiting {
		result.SkipReason = ""
	}
	if result.Rounds, err = s.visibleRounds(ctx, all); err != nil {
		return result, err
	}
	return result, nil
}

// runContainerLaunch does not keep the caller waiting for a container that takes
// long to build. The review then starts by itself.
func (s *Service) runContainerLaunch(ctx context.Context, launch reviewLaunch) (result reviewcore.TriggerResult, done bool, err error) {
	finished := make(chan struct{})
	var launched reviewcore.TriggerResult
	var launchErr error
	s.rounds.launches.Go(func() {
		defer close(finished)
		launched, launchErr = s.runLaunch(context.WithoutCancel(ctx), launch)
	})
	select {
	case <-finished:
		return launched, true, launchErr
	case <-time.After(containerStartWait):
	case <-ctx.Done():
	}
	return reviewcore.TriggerResult{}, false, nil
}

func (s *Service) queueReviews(ctx context.Context, workerID domain.SessionID, opts reviewcore.TriggerOptions, plan reviewcore.TriggerPlan) ([]string, []reviewLaunch, error) {
	r := s.rounds
	worker, ok, err := s.store.GetSession(ctx, workerID)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errors.Errorf("%w: worker session %q", ErrNotFound, workerID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return nil, nil, errors.Errorf("%w: PullCrew is closing", ErrConflict)
	}
	all, err := r.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return nil, nil, err
	}
	now := s.clock()
	entry := domain.RoundReviewer{
		SessionID: workerID, ProjectID: worker.ProjectID, ProfileID: plan.Reviewer.ProfileID, Harness: plan.Reviewer.Harness,
		TriggerSource: opts.Source, Status: domain.RoundReviewerWaiting, QueuedAt: now,
	}
	if opts.Profile != nil {
		entry.Name = opts.Profile.Name
		entry.Request.InterfaceMode, entry.Request.RequesterSessionID = opts.InterfaceMode, opts.RequesterSessionID
	} else if opts.Source != domain.ReviewTriggerAuto {
		entry.Request = domain.RoundReviewRequest{Harness: opts.Harness, Config: opts.Config, InterfaceMode: opts.InterfaceMode, RequesterSessionID: opts.RequesterSessionID}
	}
	var entries []string
	for _, due := range plan.Due {
		if opts.Source == domain.ReviewTriggerAuto && failedBefore(all, entry, due.PRURL, due.TargetSHA) {
			continue
		}
		joining := entry
		joining.PRURL, joining.TargetSHA = due.PRURL, due.TargetSHA
		var id string
		if all, id, err = s.joinRound(ctx, all, joining); err != nil {
			return nil, nil, err
		}
		entries = append(entries, id)
	}
	if len(entries) == 0 {
		return nil, nil, nil
	}
	undelivered, err := r.store.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		return nil, nil, err
	}
	launches, err := s.claimLaunches(ctx, undelivered)
	if err != nil {
		slog.Default().WarnContext(ctx, "review rounds: start waiting reviews", "session", workerID, "err", err)
	}
	return entries, launches, nil
}

// joinRound adds entry to its PR's open round, opening one when there is none.
// A reviewer already waiting there takes the newer request. Caller holds mu.
func (s *Service) joinRound(ctx context.Context, all []domain.ReviewRound, entry domain.RoundReviewer) ([]domain.ReviewRound, string, error) {
	i := slices.IndexFunc(all, func(round domain.ReviewRound) bool {
		return round.PRURL == entry.PRURL && round.Status == domain.ReviewRoundOpen
	})
	if i < 0 {
		all = append(all, domain.ReviewRound{
			ID: uuid.NewString(), SessionID: entry.SessionID, ProjectID: entry.ProjectID, PRURL: entry.PRURL,
			TargetSHA: entry.TargetSHA, Status: domain.ReviewRoundOpen, StartedAt: s.clock(),
		})
		i = len(all) - 1
	}
	round := &all[i]
	for j := range round.Reviewers {
		waiting := &round.Reviewers[j]
		if !sameReviewer(*waiting, entry) || waiting.Status != domain.RoundReviewerWaiting {
			continue
		}
		if entry.TriggerSource == domain.ReviewTriggerAuto {
			return all, waiting.ID, nil
		}
		waiting.TriggerSource, waiting.Request, waiting.Harness = entry.TriggerSource, entry.Request, entry.Harness
		return all, waiting.ID, s.rounds.store.SaveReviewRound(ctx, *round)
	}
	entry.ID, entry.RoundID = uuid.NewString(), round.ID
	round.Reviewers = append(round.Reviewers, entry)
	return all, entry.ID, s.rounds.store.SaveReviewRound(ctx, *round)
}

func sameReviewer(a, b domain.RoundReviewer) bool {
	return a.ProfileID == b.ProfileID && (a.ProfileID != "" || a.Harness == b.Harness)
}

// failedBefore reports whether an automatic reviewer already had its turn on
// this commit without giving a review.
func failedBefore(all []domain.ReviewRound, reviewer domain.RoundReviewer, prURL, sha string) bool {
	for _, round := range all {
		if round.PRURL != prURL {
			continue
		}
		for _, entry := range round.Reviewers {
			if sameReviewer(entry, reviewer) && entry.TargetSHA == sha && entry.Status.Missing() {
				return true
			}
		}
	}
	return false
}

// RunsBuiltInAutomatically reports whether the built-in reviewer is one of the
// worker's automatic reviewers.
func (s *Service) RunsBuiltInAutomatically(ctx context.Context, workerID domain.SessionID) (bool, error) {
	custom, project, err := s.automaticReviewers(ctx, workerID)
	return len(custom) == 0 || project.AutoReview, err
}

// JoinAutomatic brings the worker's automatic custom reviewers into its rounds
// and moves those rounds to the newest commits.
func (s *Service) JoinAutomatic(ctx context.Context, workerID domain.SessionID) error {
	r := s.rounds
	if r == nil {
		return nil
	}
	custom, _, err := s.automaticReviewers(ctx, workerID)
	if err != nil {
		return err
	}
	prs, err := s.store.ListPRsBySession(ctx, workerID)
	if err != nil {
		return err
	}
	var errs []error
	for _, profile := range custom {
		result, err := s.requestReview(ctx, workerID, reviewcore.TriggerOptions{
			Source: domain.ReviewTriggerAuto, Profile: &profile, Harness: profile.Harness, Config: profile.AgentConfig,
		})
		if err != nil {
			errs = append(errs, errors.Errorf("%s: %w", profile.Name, err))
		}
		if result.SkipReason == "not_idle" || result.SkipReason == "idle_threshold_not_met" {
			return errors.Join(errs...)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.frozen {
		return errors.Join(errs...)
	}
	all, err := r.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, round := range all {
		i := slices.IndexFunc(prs, func(pr domain.PullRequest) bool { return pr.URL == round.PRURL })
		if i < 0 || round.Status != domain.ReviewRoundOpen || round.TargetSHA == prs[i].HeadSHA {
			continue
		}
		round.TargetSHA = prs[i].HeadSHA
		errs = append(errs, r.store.SaveReviewRound(ctx, round))
	}
	r.wake()
	return errors.Join(errs...)
}

func (s *Service) automaticReviewers(ctx context.Context, workerID domain.SessionID) ([]domain.ReviewerProfile, domain.ProjectConfig, error) {
	if s.rounds == nil || s.customReviewers == nil {
		return nil, domain.ProjectConfig{}, nil
	}
	worker, ok, err := s.store.GetSession(ctx, workerID)
	if err != nil || !ok || worker.ProjectID == "" {
		return nil, domain.ProjectConfig{}, err
	}
	project, ok, err := s.rounds.store.GetProject(ctx, string(worker.ProjectID))
	if err != nil || !ok {
		return nil, domain.ProjectConfig{}, err
	}
	profiles, err := s.customReviewers.Automatic(ctx, worker.ProjectID)
	return profiles, project.Config, err
}

// SkipReviewer drops one reviewer's unfinished review from the worker's rounds.
func (s *Service) SkipReviewer(ctx context.Context, workerID domain.SessionID, reviewer, prURL string) error {
	if strings.TrimSpace(reviewer) == "" {
		return errors.Errorf("%w: name the reviewer to skip", ErrInvalid)
	}
	skipped, err := s.skipReviewers(ctx, workerID, reviewer, prURL, false)
	if err != nil {
		return err
	}
	if !skipped {
		return errors.Errorf("%w: reviewer %q has no unfinished review here", ErrNotFound, reviewer)
	}
	return nil
}

// ReleaseFeedback ends the worker's rounds now and sends what they hold.
// Reviewers that did not finish count as skipped.
func (s *Service) ReleaseFeedback(ctx context.Context, workerID domain.SessionID) error {
	released, err := s.skipReviewers(ctx, workerID, "", "", true)
	if err != nil {
		return err
	}
	if !released {
		return errors.Errorf("%w: no review round is holding feedback for worker %q", ErrNotFound, workerID)
	}
	if err := s.grantLocalReview(ctx, workerID); err != nil {
		return err
	}
	if s.rounds.feedback != nil {
		return s.rounds.feedback.DeliverRoundFeedback(ctx, workerID)
	}
	return nil
}

func (s *Service) skipReviewers(ctx context.Context, workerID domain.SessionID, reviewer, prURL string, end bool) (bool, error) {
	r := s.rounds
	if r == nil {
		return false, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return false, err
	}
	now := s.clock()
	found := false
	var runIDs []string
	for i := range all {
		round := &all[i]
		if round.Status != domain.ReviewRoundOpen || (prURL != "" && round.PRURL != prURL) {
			found = found || (end && round.DeliveredAt == nil)
			continue
		}
		changed := end
		for j := range round.Reviewers {
			entry := &round.Reviewers[j]
			if !entry.Status.Pending() || (reviewer != "" && !names(reviewer, *entry)) {
				continue
			}
			if entry.RunID != "" {
				runIDs = append(runIDs, entry.RunID)
			}
			endReviewer(entry, domain.RoundReviewerSkipped, now)
			changed = true
		}
		if !changed {
			continue
		}
		found = true
		if end {
			for j := range round.Plugins {
				round.Plugins[j].Released = round.Plugins[j].Released || round.Plugins[j].Status == domain.RoundPluginRunning
			}
			endRound(round, now)
		}
		if err := r.store.SaveReviewRound(ctx, *round); err != nil {
			return found, err
		}
	}
	s.cancelRunsLater(ctx, workerID, runIDs)
	r.wake()
	return found, nil
}

func names(ref string, entry domain.RoundReviewer) bool {
	ref = strings.TrimSpace(ref)
	if entry.ProfileID != "" {
		return ref == entry.ProfileID || strings.EqualFold(ref, entry.Name)
	}
	return strings.EqualFold(ref, defaultReviewerRef) || strings.EqualFold(ref, reviewcore.DefaultReviewerName) || strings.EqualFold(ref, string(entry.Harness))
}

// RetryReviewers asks again for reviews that are missing from the newest
// commit: one reviewer's, or every one when reviewer is empty.
func (s *Service) RetryReviewers(ctx context.Context, workerID domain.SessionID, reviewer, prURL string) error {
	r := s.rounds
	if r == nil {
		return errors.Errorf("%w: review rounds are unavailable", ErrInvalid)
	}
	prs, err := s.store.ListPRsBySession(ctx, workerID)
	if err != nil {
		return err
	}
	runs, err := r.store.ListReviewRunsBySession(ctx, workerID)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	all, err := r.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return err
	}
	now := s.clock()
	retried := false
	for _, pr := range prs {
		if pr.Merged || pr.Closed || (prURL != "" && pr.URL != prURL && pr.HTMLURL != prURL) {
			continue
		}
		for _, entry := range missingReviewers(all, runs, pr) {
			if reviewer != "" && !names(reviewer, entry) {
				continue
			}
			retry := domain.RoundReviewer{
				SessionID: workerID, ProjectID: entry.ProjectID, PRURL: pr.URL, ProfileID: entry.ProfileID, Name: entry.Name,
				Harness: entry.Harness, TriggerSource: domain.ReviewTriggerManual, Status: domain.RoundReviewerWaiting,
				TargetSHA: pr.HeadSHA, QueuedAt: now, Request: entry.Request,
			}
			retry.Request.RequesterSessionID = ""
			if all, _, err = s.joinRound(ctx, all, retry); err != nil {
				return err
			}
			retried = true
		}
	}
	if !retried {
		return errors.Errorf("%w: no missing review to retry", ErrNotFound)
	}
	r.wake()
	return nil
}

func missingReviewers(all []domain.ReviewRound, runs []domain.ReviewRun, pr domain.PullRequest) []domain.RoundReviewer {
	var newest []domain.RoundReviewer
	for _, round := range all {
		if round.PRURL != pr.URL {
			continue
		}
		for _, entry := range round.Reviewers {
			newest = slices.DeleteFunc(newest, func(other domain.RoundReviewer) bool { return sameReviewer(other, entry) })
			newest = append(newest, entry)
		}
	}
	return slices.DeleteFunc(newest, func(entry domain.RoundReviewer) bool {
		return !entry.Status.Missing() || entry.TargetSHA != pr.HeadSHA || slices.ContainsFunc(runs, func(run domain.ReviewRun) bool {
			return run.PRURL == pr.URL && run.TargetSHA == pr.HeadSHA && run.Verdict.Valid() &&
				run.ProfileID == entry.ProfileID && (run.ProfileID != "" || run.Harness == entry.Harness)
		})
	})
}

// notifyIncompleteRound tells the person once which reviews a round is missing.
// Reviews they skipped themselves are left out.
func (s *Service) notifyIncompleteRound(ctx context.Context, round domain.ReviewRound, worker domain.SessionRecord, pr domain.PullRequest) {
	if s.notifications == nil {
		return
	}
	var missing []string
	for _, entry := range round.Reviewers {
		if entry.Status != domain.RoundReviewerFailed && (entry.Status != domain.RoundReviewerCancelled || entry.RunID == "") {
			continue
		}
		name := entry.Name
		if name == "" {
			name = reviewcore.DefaultReviewerName
		}
		missing = append(missing, strings.TrimSuffix(name+": "+firstNonEmpty(entry.Detail, "it did not finish"), "."))
	}
	if len(missing) == 0 {
		return
	}
	intent := ports.NotificationIntent{
		Type: domain.NotificationReviewIncomplete, SessionID: worker.ID, ProjectID: worker.ProjectID, PRURL: round.PRURL,
		SessionDisplayName: worker.DisplayName, PRNumber: pr.Number, PRTitle: pr.Title, CreatedAt: s.clock(),
		SourceKey: "review_round:" + round.ID, Body: strings.Join(missing, ". ") + ".",
	}
	if domain.IsLocalReview(round.PRURL) {
		intent.PRURL, intent.PRTitle, intent.Title = "", "", "A review of "+sessionName(worker)+" did not finish"
	}
	if err := s.notifications.Notify(ctx, intent); err != nil {
		slog.Default().WarnContext(ctx, "review rounds: notify about missing reviews", "session", worker.ID, "round", round.ID, "err", err)
	}
}

// withRounds adds the worker's rounds, held feedback and combined verdicts.
func (s *Service) withRounds(ctx context.Context, workerID domain.SessionID, state reviewcore.SessionReviews) (reviewcore.SessionReviews, error) {
	if s.rounds == nil {
		reviewcore.Combine(state.Reviews, state.Runs, nil)
		return state, nil
	}
	all, err := s.rounds.store.ListReviewRoundsBySession(ctx, workerID)
	if err != nil {
		return state, err
	}
	runs, err := s.rounds.store.ListReviewRunsBySession(ctx, workerID)
	if err != nil {
		return state, err
	}
	reviewcore.Combine(state.Reviews, runs, all)
	if state.Rounds, err = s.visibleRounds(ctx, all); err != nil {
		return state, err
	}
	holding := false
	sentBack := map[string]bool{}
	for _, round := range all {
		if round.DeliveredAt != nil {
			continue
		}
		holding = true
		for _, plugin := range round.Plugins {
			if plugin.Released || plugin.Status != domain.RoundPluginChangesRequested || sentBack[plugin.WorkflowID] {
				continue
			}
			sentBack[plugin.WorkflowID] = true
			state.HeldFeedback = append(state.HeldFeedback, domain.HeldFeedback{PRURL: round.PRURL, Kind: domain.HeldFeedbackReview, Text: plugin.Message})
		}
		for _, entry := range round.Reviewers {
			i := slices.IndexFunc(runs, func(run domain.ReviewRun) bool { return run.ID == entry.RunID })
			if entry.Status == domain.RoundReviewerChangesRequested && i >= 0 && runs[i].AutoInjectReview {
				state.HeldFeedback = append(state.HeldFeedback, domain.HeldFeedback{PRURL: round.PRURL, Kind: domain.HeldFeedbackReview, Text: runs[i].Body})
			}
		}
	}
	if !holding {
		return state, nil
	}
	held, err := s.rounds.store.ListHeldFeedback(ctx, workerID)
	if err != nil {
		return state, err
	}
	for _, item := range held {
		if strings.HasPrefix(item.Key, "plugin:") {
			continue
		}
		kind := domain.HeldFeedbackComment
		switch {
		case item.Urgent:
			kind = domain.HeldFeedbackMergeConflict
		case strings.HasPrefix(item.Key, "ci:"):
			kind = domain.HeldFeedbackCIFailure
		}
		state.HeldFeedback = append(state.HeldFeedback, domain.HeldFeedback{PRURL: item.PRURL, Kind: kind, Text: item.Text})
	}
	slices.SortStableFunc(state.HeldFeedback, func(a, b domain.HeldFeedback) int { return heldRank(a.Kind) - heldRank(b.Kind) })
	return state, nil
}

func heldRank(kind domain.HeldFeedbackKind) int {
	return slices.Index([]domain.HeldFeedbackKind{
		domain.HeldFeedbackMergeConflict, domain.HeldFeedbackCIFailure, domain.HeldFeedbackReview, domain.HeldFeedbackComment,
	}, kind)
}

// earlierReviewers returns the reviewers of the last round that had some on the
// commit of a round that only plugins joined.
func earlierReviewers(all []domain.ReviewRound, round domain.ReviewRound) []domain.RoundReviewer {
	reviewers := []domain.RoundReviewer{}
	for _, earlier := range all {
		if earlier.ID == round.ID {
			break
		}
		if earlier.PRURL == round.PRURL && earlier.TargetSHA == round.TargetSHA && len(earlier.Reviewers) > 0 {
			reviewers = slices.Clone(earlier.Reviewers)
		}
	}
	return reviewers
}

// otherLocalReviewers returns the reviewers whose newest round on the commit of
// a local review's newest round is an earlier one.
func otherLocalReviewers(all []domain.ReviewRound, newest domain.ReviewRound) []domain.RoundReviewer {
	others := []domain.RoundReviewer{}
	known := func(list []domain.RoundReviewer, entry domain.RoundReviewer) bool {
		return slices.ContainsFunc(list, func(other domain.RoundReviewer) bool { return sameReviewer(other, entry) })
	}
	for _, round := range slices.Backward(all) {
		if round.ID == newest.ID || round.PRURL != newest.PRURL || round.TargetSHA != newest.TargetSHA {
			continue
		}
		for _, entry := range round.Reviewers {
			if !known(newest.Reviewers, entry) && !known(others, entry) {
				others = append(others, entry)
			}
		}
	}
	return others
}

// visibleRounds keeps each PR's newest round and every undelivered one, with
// the waiting reviewers' places in their project's queue.
func (s *Service) visibleRounds(ctx context.Context, all []domain.ReviewRound) ([]domain.ReviewRound, error) {
	newest := map[string]string{}
	for _, round := range all {
		newest[round.PRURL] = round.ID
	}
	visible := slices.DeleteFunc(slices.Clone(all), func(round domain.ReviewRound) bool {
		return round.DeliveredAt != nil && newest[round.PRURL] != round.ID
	})
	undelivered, err := s.rounds.store.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		return nil, err
	}
	var queue []domain.RoundReviewer
	for _, round := range undelivered {
		for _, entry := range round.Reviewers {
			if entry.Status == domain.RoundReviewerWaiting {
				queue = append(queue, entry)
			}
		}
	}
	slices.SortStableFunc(queue, func(a, b domain.RoundReviewer) int { return a.QueuedAt.Compare(b.QueuedAt) })
	places := map[string]int{}
	inLine := map[domain.ProjectID]int{}
	for _, entry := range queue {
		inLine[entry.ProjectID]++
		places[entry.ID] = inLine[entry.ProjectID]
	}
	for i := range visible {
		visible[i].Reviewers = slices.Clone(visible[i].Reviewers)
		if len(visible[i].Reviewers) == 0 {
			visible[i].Reviewers = earlierReviewers(all, visible[i])
		}
		if domain.IsLocalReview(visible[i].PRURL) {
			visible[i].Reviewers = append(otherLocalReviewers(all, visible[i]), visible[i].Reviewers...)
		}
		for j := range visible[i].Reviewers {
			visible[i].Reviewers[j].QueuePosition = places[visible[i].Reviewers[j].ID]
		}
	}
	return visible, nil
}
