package integration

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/autoreview"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/lifecycle"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
	reviewsvc "github.com/aoagents/agent-orchestrator/backend/internal/service/review"
	reviewersvc "github.com/aoagents/agent-orchestrator/backend/internal/service/reviewer"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/sqlitetest"
)

const roundPR = "https://github.com/acme/app/pull/7"

type roundLauncher struct {
	mu        sync.Mutex
	spawned   []string
	preflight error
	spawn     error
}

func (*roundLauncher) InterfaceMode(domain.ReviewerHarness) domain.ReviewerInterfaceMode {
	return domain.ReviewerInterfaceTUI
}
func (l *roundLauncher) Preflight(context.Context, domain.ReviewerHarness, string, ...domain.ReviewerInterfaceMode) error {
	return l.preflight
}
func (l *roundLauncher) Spawn(_ context.Context, spec reviewcore.LaunchSpec) (reviewcore.LaunchResult, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.spawn != nil {
		return reviewcore.LaunchResult{}, l.spawn
	}
	l.spawned = append(l.spawned, string(spec.WorkerID)+"/"+spec.ProfileID)
	return reviewcore.LaunchResult{HandleID: "review-" + string(spec.WorkerID) + spec.ProfileID, LaunchID: spec.LaunchID}, nil
}
func (l *roundLauncher) RestoreTerminal(ctx context.Context, spec reviewcore.LaunchSpec) (reviewcore.LaunchResult, error) {
	return l.Spawn(ctx, spec)
}
func (l *roundLauncher) Notify(ctx context.Context, _ string, spec reviewcore.LaunchSpec) error {
	_, err := l.Spawn(ctx, spec)
	return err
}
func (*roundLauncher) Alive(context.Context, string, string) (bool, error)          { return true, nil }
func (*roundLauncher) Reusable(domain.ReviewerHarness) bool                         { return true }
func (*roundLauncher) Cancel(context.Context, string, domain.ReviewerHarness) error { return nil }
func (*roundLauncher) Destroy(context.Context, string) error                        { return nil }

type roundInbox struct {
	mu   sync.Mutex
	sent []string
}

func (i *roundInbox) Send(_ context.Context, id domain.SessionID, text string) error {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.sent = append(i.sent, text)
	return nil
}

type roundNotices struct{ sent []ports.NotificationIntent }

func (n *roundNotices) Notify(_ context.Context, intent ports.NotificationIntent) error {
	if intent.Type == domain.NotificationReviewIncomplete {
		n.sent = append(n.sent, intent)
	}
	return nil
}

type roundWorld struct {
	t        *testing.T
	ctx      context.Context
	store    *sqlite.Store
	clockMu  sync.Mutex
	now      time.Time
	launcher *roundLauncher
	inbox    *roundInbox
	notices  *roundNotices
	profiles *reviewersvc.Service
	reviews  *reviewsvc.Service
	lcm      *lifecycle.Manager
	auto     *autoreview.Coordinator
	worker   domain.SessionID
	prURL    string
	mode     domain.SessionMode
	reviewer map[string]string
	poster   ports.SCMReviewPublisher
}

func (w *roundWorld) clock() time.Time {
	w.clockMu.Lock()
	defer w.clockMu.Unlock()
	w.now = w.now.Add(time.Millisecond)
	return w.now
}

func (w *roundWorld) wait(d time.Duration) {
	w.clockMu.Lock()
	defer w.clockMu.Unlock()
	w.now = w.now.Add(d)
}

func (w *roundWorld) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func newRoundWorld(t *testing.T, limit int) *roundWorld {
	t.Helper()
	w := &roundWorld{t: t, ctx: context.Background(), now: time.Now().UTC(), launcher: &roundLauncher{}, inbox: &roundInbox{}, notices: &roundNotices{}, reviewer: map[string]string{}}
	w.store = sqlitetest.MustOpen(t)
	w.must(w.store.UpsertProject(w.ctx, domain.ProjectRecord{ID: "app", Path: t.TempDir(), RegisteredAt: w.now, Config: domain.ProjectConfig{MaxReviewers: limit}}))
	w.profiles = reviewersvc.New(w.store, func(domain.ReviewerHarness) ports.ReviewerCapabilitySupport { return ports.ReviewerCapabilitySupport{} })
	for _, name := range []string{"Security", "Performance"} {
		w.addReviewer(name, domain.ReviewerModeAutomatic)
	}
	w.addReviewer("Accessibility", domain.ReviewerModeOnDemand)
	w.prURL = roundPR
	w.worker = w.addWorker(w.prURL)
	w.restart()
	return w
}

// restart replaces every in-memory part, as a new daemon would.
func (w *roundWorld) restart() {
	w.lcm = lifecycle.New(w.store, w.inbox)
	engine := reviewcore.New(reviewcore.Deps{Store: w.store, Sessions: w.store, PRs: w.store, Projects: w.store, Launcher: w.launcher, Clock: w.clock})
	w.reviews = reviewsvc.New(engine, w.store,
		reviewsvc.WithClock(w.clock), reviewsvc.WithCustomReviewers(w.profiles), reviewsvc.WithNotificationSink(w.notices),
		reviewsvc.WithReviewDoneNotifier(w.lcm), reviewsvc.WithRounds(w.store, w.lcm), reviewsvc.WithReviewPublisher(w.poster))
	w.auto = autoreview.New(w.store, w.reviews, autoreview.Config{Clock: w.clock})
}

func (w *roundWorld) addReviewer(name string, mode domain.ReviewerMode) {
	w.t.Helper()
	profile, err := w.profiles.Create(w.ctx, "app", mode, reviewersvc.Settings{Name: name, Harness: domain.ReviewerCodex})
	w.must(err)
	w.reviewer[name] = profile.ID
}

func (w *roundWorld) addWorker(prURL string) domain.SessionID {
	w.t.Helper()
	rec, err := w.store.CreateSession(w.ctx, domain.SessionRecord{
		ProjectID: "app", Kind: domain.KindWorker, Mode: w.mode, Harness: domain.HarnessCodex, CreatedAt: w.now.Add(-time.Hour), UpdatedAt: w.now,
		Activity:          domain.Activity{State: domain.ActivityIdle, LastActivityAt: w.now.Add(-10 * time.Minute)},
		AutoReviewEnabled: true, AutoInjectReview: true, AutoInjectCI: true,
		Metadata: domain.SessionMetadata{WorkspacePath: w.t.TempDir(), Branch: "feature"},
	})
	w.must(err)
	w.writePR(rec.ID, prURL, func(*domain.PullRequest) {})
	return rec.ID
}

func (w *roundWorld) writePR(id domain.SessionID, url string, change func(*domain.PullRequest)) {
	w.t.Helper()
	pr := domain.PullRequest{URL: url, HTMLURL: url, SessionID: id, Number: 7, Provider: "github", Host: "github.com", Repo: "acme/app", HeadSHA: "head-one", CI: domain.CIPassing, AutoInjectCI: true, UpdatedAt: w.clock()}
	change(&pr)
	w.must(w.store.WriteSCMObservation(w.ctx, pr, nil, nil, nil, nil, ports.ReviewWritePreserve))
}

func (w *roundWorld) failCI() {
	w.t.Helper()
	w.writePR(w.worker, w.prURL, func(pr *domain.PullRequest) { pr.CI = domain.CIFailing })
	w.must(w.lcm.ApplyPRObservation(w.ctx, w.worker, ports.PRObservation{
		Fetched: true, URL: w.prURL, Number: 7, CI: domain.CIFailing,
		Checks: []ports.PRCheckObservation{{Name: "build", CommitHash: "head-one", Status: domain.PRCheckFailed, LogTail: "undefined: foo"}},
	}))
}

func (w *roundWorld) sweep() {
	w.t.Helper()
	_, err := w.auto.EvaluateSession(w.ctx, w.worker)
	w.must(err)
}

func (w *roundWorld) advance() {
	w.t.Helper()
	w.must(w.reviews.AdvanceRounds(w.ctx))
	w.settleLaunches()
}

func (w *roundWorld) settleLaunches() {
	w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		launching := false
		rounds, err := w.store.ListUndeliveredReviewRounds(w.ctx)
		w.must(err)
		for _, round := range rounds {
			for _, entry := range round.Reviewers {
				launching = launching || (entry.Status == domain.RoundReviewerRunning && entry.RunID == "")
			}
		}
		if !launching {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	w.t.Fatal("a review never finished launching")
}

func (w *roundWorld) entry(name string) domain.RoundReviewer {
	w.t.Helper()
	return w.entryOf(w.worker, name)
}

func (w *roundWorld) entryOf(id domain.SessionID, name string) domain.RoundReviewer {
	w.t.Helper()
	rounds, err := w.store.ListReviewRoundsBySession(w.ctx, id)
	w.must(err)
	var newest domain.RoundReviewer
	for _, round := range rounds {
		for _, entry := range round.Reviewers {
			if entry.Name == name || (name == "" && entry.ProfileID == "") {
				newest = entry
			}
		}
	}
	return newest
}

func (w *roundWorld) wantStatus(name string, want domain.RoundReviewerStatus) {
	w.t.Helper()
	if got := w.entry(name); got.Status != want {
		w.t.Fatalf("%s is %q (%s: %s), want %q", name, got.Status, got.Reason, got.Detail, want)
	}
}

func (w *roundWorld) submit(name string, verdict domain.ReviewVerdict, body string) {
	w.t.Helper()
	_, err := w.reviews.Submit(w.ctx, w.worker, w.entry(name).RunID, verdict, body, "")
	w.must(err)
	w.advance()
}

func (w *roundWorld) fail(name string, reason domain.ReviewFailureReason) {
	w.t.Helper()
	now := w.clock()
	moved, err := w.store.TransitionReviewRun(w.ctx, w.entry(name).RunID, domain.ActiveReviewRunStatuses, domain.ReviewRunFailed, domain.ReviewRunPatch{FailureReason: reason, EndedAt: &now})
	w.must(err)
	if !moved {
		w.t.Fatalf("%s's run was not active", name)
	}
	w.advance()
}

func (w *roundWorld) wantSent(want int) {
	w.t.Helper()
	if len(w.inbox.sent) != want {
		w.t.Fatalf("the worker got %d messages, want %d:\n%s", len(w.inbox.sent), want, strings.Join(w.inbox.sent, "\n=====\n"))
	}
}

func (w *roundWorld) combined() domain.CombinedReview {
	w.t.Helper()
	state, err := w.reviews.List(w.ctx, w.worker)
	w.must(err)
	return state.Reviews[0].Combined
}

func (w *roundWorld) wantCombined(want domain.CombinedReviewState) {
	w.t.Helper()
	if got := w.combined(); got.State != want {
		w.t.Fatalf("combined verdict = %+v, want %q", got, want)
	}
}

func TestReviewRoundSendsOneMessageUnderTheReviewerLimit(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.sweep()
	w.wantStatus("Security", domain.RoundReviewerRunning)
	w.wantStatus("Performance", domain.RoundReviewerWaiting)

	w.failCI()
	w.wantSent(0)
	w.advance()
	w.wantStatus("Performance", domain.RoundReviewerWaiting)
	if got := w.combined(); got.State != domain.CombinedReviewReviewing || got.Total != 2 || got.Done != 0 {
		t.Fatalf("combined = %+v", got)
	}

	w.submit("Security", domain.VerdictChangesRequested, "The upload path is not checked.")
	w.wantStatus("Security", domain.RoundReviewerChangesRequested)
	w.wantStatus("Performance", domain.RoundReviewerRunning)
	w.wantSent(0)
	state, err := w.reviews.List(w.ctx, w.worker)
	w.must(err)
	var kinds []domain.HeldFeedbackKind
	for _, held := range state.HeldFeedback {
		kinds = append(kinds, held.Kind)
	}
	if !slices.Equal(kinds, []domain.HeldFeedbackKind{domain.HeldFeedbackCIFailure, domain.HeldFeedbackReview}) {
		t.Fatalf("held feedback = %v", kinds)
	}

	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(1)
	text := w.inbox.sent[0]
	ci, finding := strings.Index(text, "undefined: foo"), strings.Index(text, "The upload path is not checked.")
	if ci < 0 || finding < ci || !strings.Contains(text, "Security requested changes") {
		t.Fatalf("batch = %s", text)
	}
	w.wantCombined(domain.CombinedReviewChangesRequested)
	w.advance()
	w.sweep()
	w.advance()
	w.wantSent(1)
	if len(w.notices.sent) != 0 || len(w.launcher.spawned) != 2 {
		t.Fatalf("notices = %v, spawned = %v", w.notices.sent, w.launcher.spawned)
	}
}

type scriptedPoster struct{ errs []error }

func (p *scriptedPoster) PublishReview(context.Context, ports.SCMReviewPublishRequest) (ports.SCMReviewPublishResult, error) {
	err := p.errs[0]
	p.errs = p.errs[1:]
	return ports.SCMReviewPublishResult{ID: "555"}, err
}

func TestReviewRoundWaitsForARefusedReviewToBePosted(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.poster = &scriptedPoster{errs: []error{ports.ErrSCMRejected, ports.ErrSCMUnsupported, nil}}
	w.restart()
	w.sweep()
	w.submit("Security", domain.VerdictApproved, "Looks good.")
	w.submit("Performance", domain.VerdictApproved, "Looks good.")
	w.failCI()
	w.advance()
	w.wantSent(0)
	w.submit("Security", domain.VerdictApproved, "Looks good.")
	w.wantSent(0)
	w.wait(4 * time.Minute)
	w.advance()
	w.wantSent(1)
}

func TestReviewRoundSendsNothingWhenEveryoneApproves(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.sweep()
	w.wantStatus("Performance", domain.RoundReviewerRunning)
	w.failCI()
	w.writePR(w.worker, w.prURL, func(*domain.PullRequest) {})
	w.submit("Security", domain.VerdictApproved, "")
	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(0)
	w.wantCombined(domain.CombinedReviewApproved)
}

func TestReviewRoundFailures(t *testing.T) {
	for _, tc := range []struct {
		reason  domain.ReviewFailureReason
		retries bool
		delay   time.Duration
	}{
		{domain.ReviewFailureProcessExited, true, 0},
		{domain.ReviewFailureNeverStarted, true, 0},
		{domain.ReviewFailureTurnEndedWithoutSubmit, true, 0},
		{domain.ReviewFailureTimedOut, true, 0},
		{domain.ReviewFailureRateLimited, true, 10 * time.Minute},
		{domain.ReviewFailurePreflightFailed, false, 0},
		{domain.ReviewFailureCancelUnconfirmed, false, 0},
	} {
		t.Run(string(tc.reason), func(t *testing.T) {
			w := newRoundWorld(t, 0)
			w.sweep()
			w.submit("Performance", domain.VerdictApproved, "")
			w.fail("Security", tc.reason)
			if tc.delay > 0 {
				w.wantStatus("Security", domain.RoundReviewerWaiting)
				w.wait(tc.delay - time.Minute)
				w.advance()
				w.wantStatus("Security", domain.RoundReviewerWaiting)
				w.wait(2 * time.Minute)
				w.advance()
			}
			if tc.retries {
				w.wantStatus("Security", domain.RoundReviewerRunning)
				w.fail("Security", tc.reason)
			}
			w.wantStatus("Security", domain.RoundReviewerFailed)
			w.wantSent(0)
			got := w.combined()
			if got.State != domain.CombinedReviewIncomplete || !slices.Equal(got.Missing, []string{"Security"}) {
				t.Fatalf("combined = %+v", got)
			}
			if len(w.notices.sent) != 1 || !strings.Contains(w.notices.sent[0].Body, "Security: ") {
				t.Fatalf("notices = %+v", w.notices.sent)
			}
			w.sweep()
			w.advance()
			w.wantStatus("Security", domain.RoundReviewerFailed)

			w.must(w.reviews.RetryReviewers(w.ctx, w.worker, "", ""))
			w.wait(10 * time.Minute)
			w.advance()
			w.submit("Security", domain.VerdictApproved, "")
			w.wantCombined(domain.CombinedReviewApproved)
			if len(w.notices.sent) != 1 {
				t.Fatalf("notices = %+v", w.notices.sent)
			}
		})
	}
}

func TestReviewRoundPausesARateLimitedAgentEverywhere(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.sweep()
	w.fail("Security", domain.ReviewFailureRateLimited)
	first := w.worker
	w.worker = w.addWorker("https://github.com/acme/app/pull/8")
	w.sweep()
	w.wantStatus("Security", domain.RoundReviewerWaiting)
	w.wait(11 * time.Minute)
	w.advance()
	w.wantStatus("Security", domain.RoundReviewerRunning)
	w.worker = first
	w.wantStatus("Security", domain.RoundReviewerRunning)
}

func TestReviewRoundWithoutTheAgent(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.launcher.preflight = ports.ErrChatAuthRequired
	if _, err := w.auto.EvaluateSession(w.ctx, w.worker); err == nil {
		t.Fatal("the sweep hid that the agent is signed out")
	}
	w.advance()
	w.wantStatus("Security", domain.RoundReviewerFailed)
	w.wantStatus("Performance", domain.RoundReviewerFailed)
	if len(w.notices.sent) != 1 || !strings.Contains(w.notices.sent[0].Body, "sign in") || !strings.Contains(w.notices.sent[0].Body, "Performance") {
		t.Fatalf("notices = %+v", w.notices.sent)
	}
	w.launcher.preflight, w.launcher.spawn = nil, fmt.Errorf("no terminal")
	result, err := w.reviews.TriggerRequested(w.ctx, w.worker, reviewsvc.TriggerRequest{Reviewer: "Accessibility"})
	if err != nil || !result.Queued {
		t.Fatalf("trigger = %+v, %v", result, err)
	}
	w.advance()
	w.wantStatus("Accessibility", domain.RoundReviewerFailed)
}

func TestReviewRoundSkipAndSendNow(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.sweep()
	result, err := w.reviews.TriggerRequested(w.ctx, w.worker, reviewsvc.TriggerRequest{Reviewer: "Accessibility"})
	w.must(err)
	if !result.Queued || w.entry("Accessibility").Status != domain.RoundReviewerWaiting {
		t.Fatalf("queued = %v", result.Queued)
	}
	w.must(w.reviews.SkipReviewer(w.ctx, w.worker, "performance", ""))
	w.wantStatus("Performance", domain.RoundReviewerSkipped)
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	w.wantStatus("Accessibility", domain.RoundReviewerRunning)
	w.wantSent(0)
	w.must(w.reviews.ReleaseFeedback(w.ctx, w.worker))
	w.wantSent(1)
	w.wantStatus("Accessibility", domain.RoundReviewerSkipped)
	if len(w.notices.sent) != 0 {
		t.Fatalf("a skip must not notify: %+v", w.notices.sent)
	}
	if err := w.reviews.ReleaseFeedback(w.ctx, w.worker); err == nil {
		t.Fatal("a second release found something to send")
	}
}

func TestReviewRoundSurvivesARestart(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.sweep()
	w.failCI()
	w.fail("Security", domain.ReviewFailureDaemonRestarted)
	w.restart()
	w.advance()
	if got := w.entry("Security"); got.Status != domain.RoundReviewerRunning || got.Retries != 0 {
		t.Fatalf("Security = %+v", got)
	}
	w.wantStatus("Performance", domain.RoundReviewerWaiting)

	w.reviews.FreezeRounds()
	now := w.clock()
	_, err := w.store.TransitionReviewRun(w.ctx, w.entry("Security").RunID, domain.ActiveReviewRunStatuses, domain.ReviewRunCancelled, domain.ReviewRunPatch{CancelledBy: domain.ReviewCancelledByWorkerLifecycle, EndedAt: &now})
	w.must(err)
	w.advance()
	w.wantStatus("Performance", domain.RoundReviewerWaiting)
	w.wantSent(0)

	w.restart()
	w.advance()
	w.wantStatus("Security", domain.RoundReviewerCancelled)
	w.wantStatus("Performance", domain.RoundReviewerRunning)
	w.submit("Performance", domain.VerdictChangesRequested, "The loop is slow.")
	w.wantSent(1)
	if text := w.inbox.sent[0]; !strings.Contains(text, "undefined: foo") || !strings.Contains(text, "The loop is slow.") {
		t.Fatalf("batch = %s", text)
	}
	if len(w.notices.sent) != 1 || !strings.Contains(w.notices.sent[0].Body, "Security: Orchestrator was closed") {
		t.Fatalf("notices = %+v", w.notices.sent)
	}
	if got := w.combined(); got.State != domain.CombinedReviewChangesRequested || len(got.Missing) != 1 {
		t.Fatalf("combined = %+v", got)
	}
}

func TestReviewRoundMovesToANewCommit(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.sweep()
	w.writePR(w.worker, w.prURL, func(pr *domain.PullRequest) { pr.HeadSHA = "head-two" })
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	if got := w.entry("Performance"); got.Status != domain.RoundReviewerRunning || got.TargetSHA != "head-two" {
		t.Fatalf("Performance = %+v", got)
	}
	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(0)
	w.sweep()
	if got := w.entry("Security"); got.Status != domain.RoundReviewerRunning || got.TargetSHA != "head-two" {
		t.Fatalf("Security = %+v", got)
	}
	w.submit("Security", domain.VerdictApproved, "")
	w.wantSent(1)
	if text := w.inbox.sent[0]; !strings.Contains(text, "head-one (older than the newest commit") {
		t.Fatalf("batch = %s", text)
	}
	w.wantCombined(domain.CombinedReviewApproved)
}

func TestReviewRoundEndsWithItsPullRequest(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.sweep()
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	w.failCI()
	w.writePR(w.worker, w.prURL, func(pr *domain.PullRequest) { pr.Merged = true })
	w.advance()
	w.wantStatus("Performance", domain.RoundReviewerCancelled)
	w.advance()
	w.wantSent(0)
	if left, err := w.store.ListUndeliveredReviewRounds(w.ctx); err != nil || len(left) != 0 || len(w.notices.sent) != 0 {
		t.Fatalf("undelivered = %+v, %v; notices = %+v", left, err, w.notices.sent)
	}
}

func TestReviewRoundWaitsForTheUsersAnswer(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.sweep()
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	rec, _, err := w.store.GetSession(w.ctx, w.worker)
	w.must(err)
	rec.Activity.State = domain.ActivityWaitingInput
	w.must(w.store.UpdateSession(w.ctx, rec))
	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(0)
	rec.Activity.State = domain.ActivityIdle
	w.must(w.store.UpdateSession(w.ctx, rec))
	w.advance()
	w.wantSent(1)
}

type roundChatQueue struct{ released int }

func (q *roundChatQueue) ReleaseQueued(context.Context, domain.SessionID) error {
	q.released++
	return nil
}
func (*roundChatQueue) HasComposerDraft(domain.SessionID) bool { return false }

func TestReviewRoundStartsOneChatTurn(t *testing.T) {
	w := newRoundWorld(t, 1)
	w.mode, w.prURL = domain.SessionModeChat, "https://github.com/acme/app/pull/8"
	w.worker = w.addWorker(w.prURL)
	queue := &roundChatQueue{}
	w.lcm.SetChatQueue(queue)
	w.sweep()
	w.failCI()
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	if len(w.inbox.sent) != 0 || queue.released != 0 {
		t.Fatalf("queued %d items and started %d turns during the round", len(w.inbox.sent), queue.released)
	}
	w.submit("Performance", domain.VerdictApproved, "")
	w.advance()
	if len(w.inbox.sent) != 2 || queue.released != 1 {
		t.Fatalf("queued %d items and started %d turns:\n%s", len(w.inbox.sent), queue.released, strings.Join(w.inbox.sent, "\n=====\n"))
	}
}

func TestReviewRoundKeepsFindingsFromAWorkerThatTurnedThemOff(t *testing.T) {
	w := newRoundWorld(t, 0)
	w.sweep()
	rec, _, err := w.store.GetSession(w.ctx, w.worker)
	w.must(err)
	rec.AutoInjectReview = false
	w.must(w.store.UpdateSession(w.ctx, rec))
	if saved, _, _ := w.store.GetSession(w.ctx, w.worker); saved.AutoInjectReview {
		_, err = w.store.SetSessionAutoInjectReview(w.ctx, w.worker, false, w.clock())
		w.must(err)
	}
	w.submit("Security", domain.VerdictChangesRequested, "Check the path.")
	w.submit("Performance", domain.VerdictApproved, "")
	w.wantSent(0)
	if left, err := w.store.ListUndeliveredReviewRounds(w.ctx); err != nil || len(left) != 0 {
		t.Fatalf("undelivered = %+v, %v", left, err)
	}
}
