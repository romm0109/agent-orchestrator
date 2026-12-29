package workercheck

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

type fixture struct {
	t            *testing.T
	now          time.Time
	config       domain.ProjectConfig
	orchestrator bool
	session      domain.SessionRecord
	turn         domain.WorkerTurn
	report       domain.ReportRecord
	followUps    []domain.OrchestratorFollowUp
	interrupted  bool
	failure      string
	scopes       map[domain.ProjectID]time.Time
	questions    map[domain.SessionID]domain.WorkerQuestion
	work         domain.UnpublishedWork
	busy         bool
	sent         []string
	told         []string
	notified     []ports.NotificationIntent
	checker      *Checker
}

func (f *fixture) ListProjects(context.Context) ([]domain.ProjectRecord, error) {
	return []domain.ProjectRecord{{ID: "p", Config: f.config}}, nil
}

func (f *fixture) ListLiveSessions(context.Context) ([]domain.SessionRecord, error) {
	sessions := []domain.SessionRecord{f.session}
	if f.orchestrator {
		sessions = append(sessions, domain.SessionRecord{ID: "o", ProjectID: "p", Kind: domain.KindOrchestrator})
	}
	return sessions, nil
}

func (f *fixture) ListWorkerTurns(context.Context) (map[domain.SessionID]domain.WorkerTurn, error) {
	return map[domain.SessionID]domain.WorkerTurn{f.session.ID: f.turn}, nil
}

func (f *fixture) GetLatestReportBySession(context.Context, domain.SessionID) (domain.ReportRecord, bool, error) {
	return f.report, f.report.State != "", nil
}

func (f *fixture) ListOrchestratorFollowUps(context.Context, domain.ProjectID) ([]domain.OrchestratorFollowUp, error) {
	return f.followUps, nil
}

func (f *fixture) ListInterruptedSessions(context.Context, []domain.SessionID) (map[domain.SessionID]bool, error) {
	return map[domain.SessionID]bool{"w": f.interrupted}, nil
}

func (f *fixture) ListFailedLatestTurns(context.Context, []domain.SessionID) (map[domain.SessionID]string, error) {
	if f.failure == "" {
		return nil, nil
	}
	return map[domain.SessionID]string{"w": f.failure}, nil
}

func (f *fixture) ListWorkerQuestionScopes(context.Context) (map[domain.ProjectID]time.Time, error) {
	return f.scopes, nil
}

func (f *fixture) StartWorkerQuestionScope(_ context.Context, id domain.ProjectID, since time.Time) error {
	f.scopes[id] = since
	return nil
}

func (f *fixture) StopWorkerQuestionScope(_ context.Context, id domain.ProjectID) error {
	delete(f.scopes, id)
	return nil
}

func (f *fixture) ListWorkerQuestions(context.Context) (map[domain.SessionID]domain.WorkerQuestion, error) {
	return f.questions, nil
}

func (f *fixture) PutWorkerQuestion(_ context.Context, q domain.WorkerQuestion) error {
	f.questions[q.SessionID] = q
	return nil
}

// newFixture returns an orchestrator's worker, in a project without the pull request setting, that has just finished a turn.
func newFixture(t *testing.T) *fixture {
	start := time.Date(2026, 1, 2, 10, 0, 0, 0, time.UTC)
	f := &fixture{
		t: t, orchestrator: true, now: start,
		session: domain.SessionRecord{ID: "w", ProjectID: "p", Kind: domain.KindWorker, DisplayName: "Fix login", CreatedAt: start,
			Activity: domain.Activity{State: domain.ActivityIdle}, Metadata: domain.SessionMetadata{LatestUserPrompt: "fix it", LatestUserPromptAt: start}},
		scopes:    map[domain.ProjectID]time.Time{},
		questions: map[domain.SessionID]domain.WorkerQuestion{},
	}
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
		Tell: func(_ context.Context, _ domain.SessionRecord, note string) error {
			f.told = append(f.told, note)
			f.report = domain.ReportRecord{State: domain.ReportSilent, CreatedAt: f.now}
			return nil
		},
		Notify: func(_ context.Context, intent ports.NotificationIntent) error {
			f.notified = append(f.notified, intent)
			return nil
		},
		Now: func() time.Time { return f.now },
	})
	f.sweep()
	f.runTurn("", 0)
	return f
}

// newPublishing is newFixture with the pull request setting on and changes that have none.
func newPublishing(t *testing.T) *fixture {
	f := newFixture(t)
	f.config.OpenPRWhenDone = true
	f.work = domain.UnpublishedWork{Repos: []string{""}, Changes: "a"}
	f.scopes["p"] = f.session.CreatedAt
	return f
}

// runTurn runs a turn of a minute that ends with a report of state, if any.
func (f *fixture) runTurn(state domain.ReportState, waitFor time.Duration) {
	f.now = f.now.Add(time.Second)
	f.turn = domain.WorkerTurn{SessionID: "w", StartedAt: f.now}
	f.now = f.now.Add(time.Minute)
	f.turn.EndedAt = f.now
	if state != "" {
		f.report = domain.ReportRecord{State: state, Note: "CI", CreatedAt: f.now}
		if waitFor > 0 {
			f.report.SettlementDeadline = f.now.Add(waitFor)
		}
	}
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
	f.sweep()
}

func (f *fixture) want(sent, told, notified int) {
	f.t.Helper()
	if len(f.sent) != sent || len(f.told) != told || len(f.notified) != notified {
		f.t.Fatalf("sent %d, told %d, notified %d; want %d, %d, %d\nsent: %q\ntold: %q", len(f.sent), len(f.told), len(f.notified), sent, told, notified, f.sent, f.told)
	}
}

func TestAStoppedWorkerIsAskedAtOnceAndEachAnswerIsFinal(t *testing.T) {
	for _, state := range []domain.ReportState{domain.ReportDone, domain.ReportStuck, domain.ReportNeedsInput, domain.ReportBlocked} {
		t.Run(string(state), func(t *testing.T) {
			f := newFixture(t)
			f.after(afterStop)
			f.want(1, 0, 0)
			f.runTurn(state, 0)
			f.after(time.Hour)
			f.want(1, 0, 0)
			f.runTurn("", 0)
			f.after(afterStop)
			f.want(2, 0, 0)
		})
	}
}

func TestAWorkerThatReportedIsNotAsked(t *testing.T) {
	f := newFixture(t)
	f.runTurn(domain.ReportDone, 0)
	f.after(time.Hour)
	f.want(0, 0, 0)
}

func TestNoAnswerReachesTheOrchestratorOnce(t *testing.T) {
	f := newFixture(t)
	f.after(afterStop)
	f.session.Metadata.LatestAssistantUpdate = "The build is still running."
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(1, 1, 0)
	if !strings.Contains(f.told[0], "The build is still running.") {
		t.Fatalf("told %q", f.told[0])
	}
	f.runTurn("", 0)
	f.after(time.Hour)
	f.want(1, 1, 0)
	f.session.Metadata.LatestInteractionAt = f.now
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(2, 1, 0)
}

func TestAQuestionTheWorkerNeverStartsOnCountsAsUnanswered(t *testing.T) {
	f := newFixture(t)
	f.after(afterStop)
	f.after(unansweredAfter - time.Second)
	f.want(1, 0, 0)
	f.after(time.Second)
	f.want(1, 1, 0)
}

func TestAWaitingWorkerIsAskedAgainFiveTimes(t *testing.T) {
	f := newFixture(t)
	f.after(afterStop)
	for i := 1; i <= maxWaits; i++ {
		f.runTurn(domain.ReportWaiting, 20*time.Minute)
		f.after(20*time.Minute - time.Second)
		f.want(i, 0, 0)
		f.after(time.Second)
		f.want(i+1, 0, 0)
	}
	f.runTurn(domain.ReportWaiting, 20*time.Minute)
	f.after(20 * time.Minute)
	f.want(maxWaits+1, 1, 0)
	f.after(24 * time.Hour)
	f.want(maxWaits+1, 1, 0)
}

func TestAWaitThatEndsByItselfRunsTheSameCheck(t *testing.T) {
	f := newFixture(t)
	f.runTurn(domain.ReportWaiting, 20*time.Minute)
	f.after(time.Minute)
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(1, 0, 0)
	f.runTurn(domain.ReportWaiting, 0)
	f.after(undatedWait - time.Second)
	f.want(1, 0, 0)
	f.after(time.Second)
	f.want(2, 0, 0)
}

func TestAWaitingWorkerThatKeepsWakingItselfIsAskedFiveTimesToo(t *testing.T) {
	f := newFixture(t)
	for range maxWaits {
		f.runTurn(domain.ReportWaiting, 20*time.Minute)
		f.runTurn("", 0)
		f.after(afterStop)
	}
	f.want(maxWaits, 0, 0)
	f.runTurn(domain.ReportWaiting, 20*time.Minute)
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(maxWaits, 1, 0)
}

func TestACutShortTurnIsReportedWithoutAsking(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"stopped": func(f *fixture) { f.interrupted = true },
		"failed":  func(f *fixture) { f.failure = "usage limit" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change(f)
			f.after(userGrace - time.Second)
			f.want(0, 0, 0)
			f.after(time.Second)
			f.want(0, 1, 0)
		})
	}
}

func TestAUserChattingWithTheWorkerIsLeftAlone(t *testing.T) {
	f := newFixture(t)
	f.session.Metadata.LatestUserPrompt, f.session.Metadata.LatestUserPromptAt = "and this too", f.now
	f.runTurn("", 0)
	f.after(time.Minute)
	f.want(0, 0, 0)
	f.after(userGrace)
	f.want(1, 0, 0)
	f.session.Metadata.LatestUserPrompt, f.session.Metadata.LatestUserPromptAt = f.sent[0], f.now.Add(time.Second)
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(1, 1, 0)
}

func TestWorkersNobodyWaitsForAreLeftAlone(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"no orchestrator":    func(f *fixture) { f.orchestrator = false },
		"the user's own":     func(f *fixture) { f.session.StartedByUser = true },
		"silent workers off": func(f *fixture) { f.config.SilentWorkers = domain.SilentWorkersOff },
		"working":            func(f *fixture) { f.session.Activity.State = domain.ActivityActive },
		"asks the user":      func(f *fixture) { f.session.Activity.State = domain.ActivityWaitingInput },
		"before the update":  func(f *fixture) { f.scopes[""] = f.now },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			change(f)
			f.after(time.Hour)
			f.want(0, 0, 0)
		})
	}
	f := newFixture(t)
	f.session.StartedByUser = true
	f.followUps = []domain.OrchestratorFollowUp{{Status: domain.FollowUpOpen, TargetSessionID: "w"}}
	f.after(time.Hour)
	f.want(1, 0, 0)
}

func TestADoneWorkerWithoutAPullRequestIsRemindedOnceThenTheUserIsTold(t *testing.T) {
	f := newPublishing(t)
	f.after(afterStop)
	f.want(1, 0, 0)
	if !strings.Contains(f.sent[0], "ao session skip-pr") {
		t.Fatalf("question = %q", f.sent[0])
	}
	f.runTurn(domain.ReportDone, 0)
	f.after(afterDone)
	f.want(2, 0, 0)
	f.runTurn("", 0)
	f.after(afterDone)
	f.want(2, 0, 1)
	if n := f.notified[0]; n.Type != domain.NotificationPullRequestMissing || !strings.HasPrefix(n.Title, "Fix login ") {
		t.Fatalf("notification = %+v", n)
	}
	f.runTurn(domain.ReportDone, 0)
	f.after(time.Hour)
	f.want(2, 0, 1)
	f.work.Changes = "b"
	f.runTurn(domain.ReportDone, 0)
	f.after(time.Hour)
	f.want(3, 0, 1)
}

func TestAPullRequestAfterTheReminderEndsTheCheck(t *testing.T) {
	f := newPublishing(t)
	f.runTurn(domain.ReportDone, 0)
	f.work.Repos = []string{"api", "web"}
	f.after(afterDone)
	f.want(1, 0, 0)
	if !strings.Contains(f.sent[0], "in each repository you changed (api, web)") {
		t.Fatalf("reminder = %q", f.sent[0])
	}
	f.work = domain.UnpublishedWork{}
	f.runTurn("", 0)
	f.after(time.Hour)
	f.want(1, 0, 0)
}

func TestTheUsersOwnWorkerIsAskedOnlyAboutUnpublishedChanges(t *testing.T) {
	f := newPublishing(t)
	f.session.StartedByUser = true
	f.after(userGrace)
	f.want(1, 0, 0)
	f.runTurn("", 0)
	f.after(afterStop)
	f.want(1, 0, 1)
	f.runTurn("", 0)
	f.after(time.Hour)
	f.want(1, 0, 1)
	f.work = domain.UnpublishedWork{}
	f.runTurn("", 0)
	f.after(time.Hour)
	f.want(1, 0, 1)
}

func TestPullRequestsAreNotAskedForWhenSkippedOrOff(t *testing.T) {
	for name, change := range map[string]func(*fixture){
		"off":     func(f *fixture) { f.config.OpenPRWhenDone = false },
		"skipped": func(f *fixture) { f.questions["w"] = domain.WorkerQuestion{SessionID: "w", SkippedAt: f.now} },
		"routine": func(f *fixture) { f.session.RequestedOutput = domain.RequestedOutputRoutine },
	} {
		t.Run(name, func(t *testing.T) {
			f := newPublishing(t)
			change(f)
			f.runTurn(domain.ReportDone, 0)
			f.after(time.Hour)
			f.want(0, 0, 0)
		})
	}
}

func TestABusyWorkerIsAskedLater(t *testing.T) {
	f := newFixture(t)
	f.busy = true
	f.after(time.Minute)
	f.want(0, 0, 0)
	f.busy = false
	f.after(sweepInterval)
	f.want(1, 0, 0)
}

func TestAWorkerAnsweredInTheTurnItReportedInIsAsked(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answered time.Duration
		sent     int
	}{{"never", -time.Second, 0}, {"before the turn ended", 30 * time.Second, 1}, {"after the turn ended", 2 * time.Minute, 0}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.runTurn(domain.ReportBlocked, 0)
			f.report.CreatedAt = f.turn.StartedAt.Add(time.Second)
			f.session.Metadata.LatestInteractionAt = f.turn.StartedAt.Add(tc.answered)
			f.after(5 * time.Minute)
			f.want(tc.sent, 0, 0)
		})
	}
}
