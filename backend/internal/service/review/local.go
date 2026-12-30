package review

import (
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
)

const localSettleInterval = 10 * time.Second

// LocalStore persists the reviews of changes that are only on this computer.
type LocalStore interface {
	GetSession(ctx context.Context, id domain.SessionID) (domain.SessionRecord, bool, error)
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ListLiveSessions(ctx context.Context) ([]domain.SessionRecord, error)
	ListPRsBySession(ctx context.Context, id domain.SessionID) ([]domain.PullRequest, error)
	ListLocalChanges(ctx context.Context, id domain.SessionID) ([]domain.LocalChange, error)
	ReplaceLocalChanges(ctx context.Context, id domain.SessionID, changes []domain.LocalChange) error
	GetLocalReviewProgress(ctx context.Context, id domain.SessionID) (domain.LocalReviewProgress, error)
	PutLocalReviewProgress(ctx context.Context, p domain.LocalReviewProgress) error
	MarkReviewRoundDelivered(ctx context.Context, id string, at time.Time) error
	ListWorkerQuestions(ctx context.Context) (map[domain.SessionID]domain.WorkerQuestion, error)
}

// LocalDeps are what reviews of local changes need besides the review service.
// Store lists the worker's real pull requests.
type LocalDeps struct {
	Store   LocalStore
	Capture func(ctx context.Context, id domain.SessionID, previous []domain.LocalChange) ([]domain.LocalChange, error)
	// Send messages an idle worker, and reports false when it cannot take the message now.
	Send func(ctx context.Context, id domain.SessionID, message string) (bool, error)
	// Message delivers what the person asked for, queued while the worker is busy.
	Message func(ctx context.Context, id domain.SessionID, message string) error
	// Lines follows a file's lines from one captured commit to another.
	Lines func(ctx context.Context, id domain.SessionID, repo, from, to, path string) (func(int) int, error)
}

type localReviews struct {
	LocalDeps
	mu      sync.Mutex
	settled time.Time
}

// WithLocalReviews reviews a worker's changes on this computer in projects set to that.
func WithLocalReviews(deps LocalDeps) Option {
	return func(s *Service) { s.local = &localReviews{LocalDeps: deps} }
}

// Targets returns what a worker's reviews read: its local changes as pull
// requests in projects that review on this computer, otherwise its pull requests.
func Targets(ctx context.Context, store LocalStore, id domain.SessionID) ([]domain.PullRequest, error) {
	_, _, local, err := reviewsLocally(ctx, store, id)
	if err != nil || !local {
		if err != nil {
			return nil, err
		}
		return store.ListPRsBySession(ctx, id)
	}
	changes, err := store.ListLocalChanges(ctx, id)
	if err != nil {
		return nil, err
	}
	targets := make([]domain.PullRequest, 0, len(changes))
	for _, change := range changes {
		targets = append(targets, change.PullRequest())
	}
	return targets, nil
}

func reviewsLocally(ctx context.Context, store LocalStore, id domain.SessionID) (domain.SessionRecord, domain.ProjectConfig, bool, error) {
	worker, ok, err := store.GetSession(ctx, id)
	if err != nil || !ok || worker.ProjectID == "" {
		return worker, domain.ProjectConfig{}, false, err
	}
	project, ok, err := store.GetProject(ctx, string(worker.ProjectID))
	return worker, project.Config, err == nil && ok && project.ReviewsLocally(worker), err
}

// CaptureLocalChanges records what a worker's local reviews read next. It does
// nothing where reviews happen on the pull request.
func (s *Service) CaptureLocalChanges(ctx context.Context, id domain.SessionID) error {
	_, err := s.captureLocal(ctx, id)
	return err
}

func (s *Service) captureLocal(ctx context.Context, id domain.SessionID) (bool, error) {
	if s.local == nil {
		return false, nil
	}
	worker, _, local, err := reviewsLocally(ctx, s.local.Store, id)
	if err != nil || !local {
		return false, err
	}
	s.local.mu.Lock()
	defer s.local.mu.Unlock()
	previous, err := s.local.Store.ListLocalChanges(ctx, id)
	if err != nil {
		return true, err
	}
	changes, err := s.local.Capture(ctx, id, previous)
	if err != nil {
		return true, err
	}
	if slices.EqualFunc(previous, changes, func(a, b domain.LocalChange) bool {
		if worker.Activity.LastActivityAt.After(a.CapturedAt) {
			return false
		}
		a.CapturedAt = b.CapturedAt
		return a == b
	}) {
		return true, nil
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	if err != nil {
		return true, err
	}
	if progress.StuckOn != "" && progress.StuckOn != domain.LocalChangesKey(changes) {
		if err := s.startOverLocal(ctx, id, progress); err != nil {
			return true, err
		}
	}
	return true, s.local.Store.ReplaceLocalChanges(ctx, id, changes)
}

// startOverLocal drops the review the person was asked about: the code changed
// without it, so they took it from there.
func (s *Service) startOverLocal(ctx context.Context, id domain.SessionID, progress domain.LocalReviewProgress) error {
	progress.Fixes, progress.Granted, progress.StuckAt, progress.StuckOn = 0, false, time.Time{}, ""
	if err := s.local.Store.PutLocalReviewProgress(ctx, progress); err != nil || s.rounds == nil {
		return err
	}
	all, err := s.rounds.store.ListReviewRoundsBySession(ctx, id)
	if err != nil {
		return err
	}
	for _, round := range all {
		if domain.IsLocalReview(round.PRURL) && round.Status == domain.ReviewRoundEnded && round.DeliveredAt == nil {
			if err := s.local.Store.MarkReviewRoundDelivered(ctx, round.ID, s.clock()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) captureForReview(ctx context.Context, id domain.SessionID) (bool, error) {
	local, err := s.captureLocal(ctx, id)
	if err != nil || !local {
		return local, err
	}
	changes, err := s.local.Store.ListLocalChanges(ctx, id)
	if err == nil && len(changes) == 0 {
		err = errors.Errorf("%w: worker %q has no changes to review yet; reviews in this project read the changes on this computer, no pull request is needed", ErrInvalid, id)
	}
	return true, err
}

// grantLocalReview lets the worker have one review more than the limit.
func (s *Service) grantLocalReview(ctx context.Context, id domain.SessionID) error {
	if s.local == nil {
		return nil
	}
	worker, config, local, err := reviewsLocally(ctx, s.local.Store, id)
	if err != nil || !local {
		return err
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	if err != nil || !progress.AtReviewLimit(worker, config) {
		return err
	}
	progress.Granted, progress.StuckAt, progress.StuckOn = true, time.Time{}, ""
	return s.local.Store.PutLocalReviewProgress(ctx, progress)
}

func (s *Service) localReview(ctx context.Context, id domain.SessionID, state reviewcore.SessionReviews) (*domain.LocalReview, error) {
	if s.local == nil {
		return nil, nil
	}
	worker, config, local, err := reviewsLocally(ctx, s.local.Store, id)
	if err != nil || !local {
		return nil, err
	}
	changes, err := s.local.Store.ListLocalChanges(ctx, id)
	if err != nil {
		return nil, err
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	if err != nil {
		return nil, err
	}
	prs, err := s.local.Store.ListPRsBySession(ctx, id)
	if err != nil {
		return nil, err
	}
	review := &domain.LocalReview{
		Limit: config.ReviewLimitOrDefault(), OpensPullRequest: worker.AutoReviewEnabled && (config.OpenPRWhenDone || hasOpenPR(prs)),
		Changes: []domain.LocalReviewedRepo{},
	}
	for _, change := range changes {
		repo := domain.LocalReviewedRepo{URL: change.URL(), Folder: change.Folder, Repo: change.Repo, HeadSHA: change.HeadSHA, BaseSHA: change.BaseSHA}
		if pr, ok := publishedAs(change, prs); ok {
			repo.PullRequestURL = firstNonEmpty(pr.HTMLURL, pr.URL)
		}
		review.Changes = append(review.Changes, repo)
	}
	review.State = localState(changes, state.Reviews, progress, worker, config)
	review.Publishing = len(changes) > 0 && progress.PublishedOn == domain.LocalChangesKey(changes) &&
		slices.ContainsFunc(review.Changes, func(repo domain.LocalReviewedRepo) bool { return repo.PullRequestURL == "" })
	if err := s.addLocalComments(ctx, id, changes, review); err != nil {
		return nil, err
	}
	return review, nil
}

// publishedAs finds the open pull request that already has change.
func publishedAs(change domain.LocalChange, prs []domain.PullRequest) (domain.PullRequest, bool) {
	i := slices.IndexFunc(prs, func(pr domain.PullRequest) bool {
		return !pr.Merged && !pr.Closed && change.Committed && pr.HeadSHA == change.CommitSHA
	})
	if i < 0 {
		return domain.PullRequest{}, false
	}
	return prs[i], true
}

func localState(changes []domain.LocalChange, reviews []reviewcore.PRReviewState, progress domain.LocalReviewProgress, worker domain.SessionRecord, config domain.ProjectConfig) domain.LocalReviewState {
	if len(changes) == 0 {
		return domain.LocalReviewNoChanges
	}
	found := map[domain.CombinedReviewState]bool{}
	for _, review := range reviews {
		if domain.IsLocalReview(review.PRURL) {
			found[review.Combined.State] = true
		}
	}
	switch {
	case found[domain.CombinedReviewReviewing]:
		return domain.LocalReviewReviewing
	case progress.StuckOn == domain.LocalChangesKey(changes) && progress.AtReviewLimit(worker, config):
		return domain.LocalReviewStuck
	case found[domain.CombinedReviewChangesRequested]:
		return domain.LocalReviewChangesRequested
	case found[domain.CombinedReviewIncomplete]:
		return domain.LocalReviewIncomplete
	case found[domain.CombinedReviewApproved] && !found[domain.CombinedReviewNotReviewed]:
		return domain.LocalReviewApproved
	default:
		return domain.LocalReviewNotReviewed
	}
}

// settleLocalReviews acts on what became of each worker's local reviews: it asks
// the person at the limit, and has approved changes published where the project
// wants that.
func (s *Service) settleLocalReviews(ctx context.Context) {
	if s.local == nil || s.rounds == nil || s.clock().Sub(s.local.settled) < localSettleInterval {
		return
	}
	s.local.settled = s.clock()
	sessions, err := s.local.Store.ListLiveSessions(ctx)
	if err != nil {
		slog.Default().WarnContext(ctx, "local reviews: list workers", "err", err)
		return
	}
	for i := range sessions {
		if sessions[i].Kind != domain.KindWorker || !sessions[i].AutoReviewEnabled || sessions[i].ProjectID == "" {
			continue
		}
		if err := s.settleLocalReview(ctx, sessions[i].ID); err != nil && ctx.Err() == nil {
			slog.Default().WarnContext(ctx, "local reviews: settle", "session", sessions[i].ID, "err", err)
		}
	}
}

func (s *Service) settleLocalReview(ctx context.Context, id domain.SessionID) error {
	worker, config, local, err := reviewsLocally(ctx, s.local.Store, id)
	if err != nil || !local {
		return err
	}
	changes, err := s.local.Store.ListLocalChanges(ctx, id)
	if err != nil || len(changes) == 0 {
		return err
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	if err != nil {
		return err
	}
	key := domain.LocalChangesKey(changes)
	if progress.PublishedOn == key {
		return nil
	}
	runs, err := s.rounds.store.ListReviewRunsBySession(ctx, id)
	if err != nil {
		return err
	}
	rounds, err := s.rounds.store.ListReviewRoundsBySession(ctx, id)
	if err != nil {
		return err
	}
	reviews := make([]reviewcore.PRReviewState, 0, len(changes))
	for _, change := range changes {
		reviews = append(reviews, reviewcore.PRReviewState{PRURL: change.URL(), TargetSHA: change.HeadSHA})
	}
	reviewcore.Combine(reviews, runs, rounds)
	switch localState(changes, reviews, progress, worker, config) {
	case domain.LocalReviewChangesRequested:
		waiting := slices.ContainsFunc(rounds, func(round domain.ReviewRound) bool {
			return domain.IsLocalReview(round.PRURL) && round.DeliveredAt == nil
		})
		if !waiting || !progress.AtReviewLimit(worker, config) {
			return nil
		}
		progress.StuckAt, progress.StuckOn = s.clock(), key
		if err := s.local.Store.PutLocalReviewProgress(ctx, progress); err != nil {
			return err
		}
		return s.notifyLocal(ctx, worker, domain.NotificationReviewChangesRequested, "local_review_stuck:"+string(id)+":"+strconv.FormatInt(progress.StuckAt.UnixNano(), 36),
			sessionName(worker)+" needs your decision",
			"The reviewers still ask for changes after "+strconv.Itoa(progress.Fixes+1)+" reviews. No pull request was opened. Allow another round, fix it yourself, or open the pull request anyway.")
	case domain.LocalReviewApproved:
		return s.settleApproved(ctx, worker, config, changes, progress, key)
	default:
		return nil
	}
}

func (s *Service) settleApproved(ctx context.Context, worker domain.SessionRecord, config domain.ProjectConfig, changes []domain.LocalChange, progress domain.LocalReviewProgress, key string) error {
	prs, err := s.local.Store.ListPRsBySession(ctx, worker.ID)
	if err != nil {
		return err
	}
	questions, err := s.local.Store.ListWorkerQuestions(ctx)
	if err != nil {
		return err
	}
	open := hasOpenPR(prs)
	publishes := open || (config.OpenPRWhenDone && worker.RequestedOutput == "" && questions[worker.ID].SkippedAt.IsZero())
	if progress.ApprovedOn != key {
		progress.ApprovedOn = key
		progress.Fixes, progress.Granted, progress.StuckAt, progress.StuckOn = 0, false, time.Time{}, ""
		if err := s.local.Store.PutLocalReviewProgress(ctx, progress); err != nil {
			return err
		}
		body := "The reviewers approved the changes. They are still only on this computer."
		if publishes {
			body = "The reviewers approved the changes. The worker publishes them now."
		}
		if err := s.notifyLocal(ctx, worker, domain.NotificationReviewCompleted, "local_review_approved:"+string(worker.ID)+":"+strconv.FormatInt(s.clock().UnixNano(), 36), sessionName(worker)+" is ready for you", body); err != nil {
			return err
		}
	}
	if !publishes {
		return nil
	}
	published := !slices.ContainsFunc(changes, func(change domain.LocalChange) bool {
		_, ok := publishedAs(change, prs)
		return !ok
	})
	if !published {
		if s.local.Send == nil {
			return nil
		}
		sent, err := s.local.Send(ctx, worker.ID, "PullCrew: the reviewers approved your changes, so you can publish them now. "+publishMessage(changes, open)+
			"\n\nPublish the code exactly as it was reviewed. If you still need to change it, do that first and stop without pushing: it is reviewed again.")
		if err != nil || !sent {
			return err
		}
	}
	progress.PublishedOn = key
	return s.local.Store.PutLocalReviewProgress(ctx, progress)
}

func publishMessage(changes []domain.LocalChange, open bool) string {
	step := "Commit what is not committed yet, push your branch and open a pull request (on GitLab, a merge request) with a clear title and description."
	if len(changes) > 1 {
		repos := make([]string, 0, len(changes))
		for _, change := range changes {
			repos = append(repos, firstNonEmpty(change.Folder, "the workspace root"))
		}
		step += " Open one in each repository you changed: " + strings.Join(repos, ", ") + "."
	}
	step += " If you changed the user's own folder instead of your copy, publish only what you changed for this task and leave the user's other changes there alone."
	if open {
		step += " Where a pull request is already open, push to it instead and update its description if needed."
	}
	return step
}

func (s *Service) notifyLocal(ctx context.Context, worker domain.SessionRecord, kind domain.NotificationType, key, title, body string) error {
	if s.notifications == nil {
		return nil
	}
	return s.notifications.Notify(ctx, ports.NotificationIntent{
		Type: kind, SessionID: worker.ID, ProjectID: worker.ProjectID, SessionDisplayName: worker.DisplayName,
		CreatedAt: s.clock(), SourceKey: key, Title: title, Body: body,
	})
}

// HoldsPublishing reports whether a worker's changes wait for its automatic
// local reviews before it is asked for a pull request.
func (s *Service) HoldsPublishing(ctx context.Context, id domain.SessionID) (bool, error) {
	if s.local == nil {
		return false, nil
	}
	worker, _, local, err := reviewsLocally(ctx, s.local.Store, id)
	if err != nil || !local || !worker.AutoReviewEnabled {
		return false, err
	}
	changes, err := s.local.Store.ListLocalChanges(ctx, id)
	if err != nil {
		return false, err
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	return len(changes) == 0 || progress.PublishedOn != domain.LocalChangesKey(changes), err
}

func sessionName(session domain.SessionRecord) string {
	return firstNonEmpty(session.DisplayName, string(session.ID))
}

var inlineFinding = regexp.MustCompile(`\[\[([^\[\]\n]+?):(LEFT:)?(\d+)\]\]`)

// inlineFindings takes the findings out of a review text that marks each as
// [[file:line]], for reviewers whose shell rules allow only the text.
func inlineFindings(body string) (string, []domain.ReviewFinding) {
	marks := inlineFinding.FindAllStringSubmatchIndex(body, -1)
	if len(marks) == 0 {
		return body, nil
	}
	var findings []domain.ReviewFinding
	for i, mark := range marks {
		end := len(body)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		line, err := strconv.Atoi(body[mark[6]:mark[7]])
		text := strings.TrimSpace(body[mark[1]:end])
		if err != nil || text == "" {
			continue
		}
		side := "RIGHT"
		if mark[4] >= 0 {
			side = "LEFT"
		}
		findings = append(findings, domain.ReviewFinding{Path: strings.TrimSpace(body[mark[2]:mark[3]]), Line: line, Side: side, Body: text})
	}
	return firstNonEmpty(strings.TrimSpace(body[:marks[0][0]]), "Asks for the changes below."), findings
}
