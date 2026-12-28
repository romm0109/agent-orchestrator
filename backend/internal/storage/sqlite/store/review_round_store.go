package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/storage/sqlite/gen"
)

// SaveReviewRound writes a round, its reviewers and its plugins together. A recorded
// delivery is never undone.
func (s *Store) SaveReviewRound(ctx context.Context, round domain.ReviewRound) error {
	reviewers := make([]gen.SaveReviewRoundReviewerParams, 0, len(round.Reviewers))
	for _, r := range round.Reviewers {
		request, err := json.Marshal(r.Request)
		if err != nil {
			return errors.Errorf("encode the review request of %s: %w", r.ID, err)
		}
		reviewers = append(reviewers, gen.SaveReviewRoundReviewerParams{
			ID: r.ID, RoundID: round.ID, SessionID: round.SessionID, PRURL: round.PRURL,
			ProfileID: r.ProfileID, Name: r.Name, Harness: r.Harness, TriggerSource: r.TriggerSource,
			Status: r.Status, Reason: r.Reason, Detail: r.Detail, TargetSha: r.TargetSHA, RunID: r.RunID,
			Retries: int64(r.Retries), RetryAt: timePtrToNullTime(r.RetryAt), Request: string(request),
			QueuedAt: r.QueuedAt, StartedAt: timePtrToNullTime(r.StartedAt), EndedAt: timePtrToNullTime(r.EndedAt),
		})
	}
	var projectID *domain.ProjectID
	if round.ProjectID != "" {
		projectID = &round.ProjectID
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.inTx(ctx, "save review round", func(q *gen.Queries) error {
		if err := q.SaveReviewRound(ctx, gen.SaveReviewRoundParams{
			ID: round.ID, SessionID: round.SessionID, ProjectID: projectID, PRURL: round.PRURL,
			TargetSha: round.TargetSHA, Status: round.Status, StartedAt: round.StartedAt,
			EndedAt: timePtrToNullTime(round.EndedAt), DeliveredAt: timePtrToNullTime(round.DeliveredAt),
		}); err != nil {
			return err
		}
		for _, reviewer := range reviewers {
			if err := q.SaveReviewRoundReviewer(ctx, reviewer); err != nil {
				return err
			}
		}
		for _, p := range round.Plugins {
			if err := q.SaveReviewRoundPlugin(ctx, gen.SaveReviewRoundPluginParams{
				RoundID: round.ID, WorkflowID: p.WorkflowID, Name: p.Name, TargetSha: p.TargetSHA, Released: p.Released, JoinedAt: p.JoinedAt,
			}); err != nil {
				return err
			}
		}
		return nil
	})
}

// ListUndeliveredReviewRounds returns every round that is open or still owes
// its worker feedback, oldest first.
func (s *Store) ListUndeliveredReviewRounds(ctx context.Context) ([]domain.ReviewRound, error) {
	rows, err := s.qr.ListUndeliveredReviewRounds(ctx)
	if err != nil {
		return nil, errors.Errorf("list undelivered review rounds: %w", err)
	}
	return s.reviewRounds(ctx, rows)
}

// ListReviewRoundsBySession returns a worker's rounds, oldest first.
func (s *Store) ListReviewRoundsBySession(ctx context.Context, id domain.SessionID) ([]domain.ReviewRound, error) {
	rows, err := s.qr.ListReviewRoundsBySession(ctx, id)
	if err != nil {
		return nil, errors.Errorf("list review rounds of %s: %w", id, err)
	}
	return s.reviewRounds(ctx, rows)
}

func (s *Store) reviewRounds(ctx context.Context, rows []gen.ReviewRound) ([]domain.ReviewRound, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	rounds := make([]domain.ReviewRound, 0, len(rows))
	index := make(map[string]int, len(rows))
	ids := make([]string, 0, len(rows))
	for _, r := range rows {
		round := domain.ReviewRound{
			ID: r.ID, SessionID: r.SessionID, PRURL: r.PRURL, TargetSHA: r.TargetSha, Status: r.Status,
			StartedAt: r.StartedAt, EndedAt: nullTimeToTimePtr(r.EndedAt), DeliveredAt: nullTimeToTimePtr(r.DeliveredAt),
			Reviewers: []domain.RoundReviewer{}, Plugins: []domain.RoundPlugin{},
		}
		if r.ProjectID != nil {
			round.ProjectID = *r.ProjectID
		}
		index[r.ID] = len(rounds)
		ids = append(ids, r.ID)
		rounds = append(rounds, round)
	}
	encoded, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	reviewers, err := s.qr.ListReviewRoundReviewersByRounds(ctx, string(encoded))
	if err != nil {
		return nil, errors.Errorf("list round reviewers: %w", err)
	}
	for _, row := range reviewers {
		reviewer, err := roundReviewerFromRow(row)
		if err != nil {
			return nil, err
		}
		round := &rounds[index[row.RoundID]]
		reviewer.ProjectID = round.ProjectID
		round.Reviewers = append(round.Reviewers, reviewer)
	}
	plugins, err := s.qr.ListReviewRoundPluginsByRounds(ctx, string(encoded))
	if err != nil {
		return nil, errors.Errorf("list round plugins: %w", err)
	}
	for _, p := range plugins {
		round := &rounds[index[p.RoundID]]
		round.Plugins = append(round.Plugins, domain.RoundPlugin{
			WorkflowID: p.WorkflowID, PluginID: domain.PluginID(p.PluginID), Name: p.Name, Detail: p.Reason, TargetSHA: p.TargetSha,
			Status:   domain.NewRoundPluginStatus(domain.PluginWorkflowState(p.State), p.Released),
			JoinedAt: p.JoinedAt, Released: p.Released, Event: p.Event, Message: p.Message,
		})
	}
	return rounds, nil
}

func roundReviewerFromRow(r gen.ReviewRoundReviewer) (domain.RoundReviewer, error) {
	reviewer := domain.RoundReviewer{
		ID: r.ID, RoundID: r.RoundID, SessionID: r.SessionID, PRURL: r.PRURL, ProfileID: r.ProfileID,
		Name: r.Name, Harness: r.Harness, TriggerSource: r.TriggerSource, Status: r.Status, Reason: r.Reason,
		Detail: r.Detail, TargetSHA: r.TargetSha, RunID: r.RunID, Retries: int(r.Retries),
		RetryAt: nullTimeToTimePtr(r.RetryAt), QueuedAt: r.QueuedAt,
		StartedAt: nullTimeToTimePtr(r.StartedAt), EndedAt: nullTimeToTimePtr(r.EndedAt),
	}
	if err := json.Unmarshal([]byte(r.Request), &reviewer.Request); err != nil {
		return domain.RoundReviewer{}, errors.Errorf("decode the review request of %s: %w", r.ID, err)
	}
	return reviewer, nil
}

// MarkReviewRoundDelivered records that an ended round owes its worker nothing
// more.
func (s *Store) MarkReviewRoundDelivered(ctx context.Context, id string, at time.Time) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.qw.MarkReviewRoundDelivered(ctx, gen.MarkReviewRoundDeliveredParams{DeliveredAt: sql.NullTime{Time: at, Valid: true}, ID: id})
}

// SaveHeldFeedback stores the feedback a round holds back from id. No items
// removes it.
func (s *Store) SaveHeldFeedback(ctx context.Context, id domain.SessionID, items []domain.HeldNudge, at time.Time) error {
	encoded, err := json.Marshal(items)
	if err != nil {
		return errors.Errorf("encode held feedback of %s: %w", id, err)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if len(items) == 0 {
		return s.qw.DeleteReviewHeldFeedback(ctx, id)
	}
	return s.qw.SaveReviewHeldFeedback(ctx, gen.SaveReviewHeldFeedbackParams{SessionID: id, Items: string(encoded), UpdatedAt: at})
}

// ListHeldFeedback returns the feedback held back from id.
func (s *Store) ListHeldFeedback(ctx context.Context, id domain.SessionID) ([]domain.HeldNudge, error) {
	encoded, err := s.qr.GetReviewHeldFeedback(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, errors.Errorf("read held feedback of %s: %w", id, err)
	}
	var items []domain.HeldNudge
	if err := json.Unmarshal([]byte(encoded), &items); err != nil {
		return nil, errors.Errorf("decode held feedback of %s: %w", id, err)
	}
	return items, nil
}

// ListActiveReviewers returns the reviewers working in a project right now.
func (s *Store) ListActiveReviewers(ctx context.Context, id domain.ProjectID) ([]domain.WorkerReviewer, error) {
	rows, err := s.qr.ListActiveReviewersByProject(ctx, &id)
	if err != nil {
		return nil, errors.Errorf("list active reviewers of %s: %w", id, err)
	}
	reviewers := make([]domain.WorkerReviewer, 0, len(rows))
	for _, r := range rows {
		reviewers = append(reviewers, domain.WorkerReviewer{SessionID: r.SessionID, ReviewerKey: domain.ReviewerKey{Harness: r.Harness, ProfileID: r.ProfileID}})
	}
	return reviewers, nil
}

// LatestReviewRateLimit returns when harness last stopped a review at its rate
// limit.
func (s *Store) LatestReviewRateLimit(ctx context.Context, harness domain.ReviewerHarness) (time.Time, bool, error) {
	at, err := s.qr.LatestRateLimitedReviewRun(ctx, harness)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}
	return at.Time, at.Valid, err
}

// withRoundReviewers adds to runs the reviewers of a PR's newest commit that
// have no run saying so: one waiting for its turn, or one whose missing review
// another reviewer's verdict would hide.
func (s *Store) withRoundReviewers(ctx context.Context, runs map[domain.SessionID][]domain.CurrentHeadReviewRun, encodedIDs string) error {
	rows, err := s.qr.ListCurrentRoundReviewersBySessions(ctx, encodedIDs)
	if err != nil {
		return errors.Errorf("list current round reviewers: %w", err)
	}
	type reviewerOnPR struct {
		id      domain.SessionID
		prURL   string
		profile string
		harness domain.ReviewerHarness
	}
	newest := map[reviewerOnPR]gen.ReviewRoundReviewer{}
	for _, row := range rows {
		key := reviewerOnPR{row.SessionID, row.PRURL, row.ProfileID, row.Harness}
		if key.profile != "" {
			key.harness = ""
		}
		newest[key] = row
	}
	for key, row := range newest {
		run := domain.CurrentHeadReviewRun{SessionID: key.id, Harness: row.Harness, ProfileID: row.ProfileID, PRURL: row.PRURL, ID: row.ID, CreatedAt: row.QueuedAt}
		reviewed, othersReviewed, hasRun := false, false, false
		for _, r := range runs[key.id] {
			if r.PRURL != row.PRURL {
				continue
			}
			own := r.ProfileID == row.ProfileID && (r.ProfileID != "" || r.Harness == row.Harness)
			hasRun = hasRun || own
			reviewed = reviewed || (own && r.Verdict.Valid())
			othersReviewed = othersReviewed || (!own && r.Verdict.Valid())
		}
		switch {
		case row.Status.Pending():
			run.Status = domain.ReviewRunQueued
		case reviewed || (hasRun && !othersReviewed):
			continue
		default:
			run.Status = domain.ReviewRunCancelled
		}
		runs[key.id] = append(runs[key.id], run)
	}
	return s.withRoundPlugins(ctx, runs, encodedIDs)
}

// withRoundPlugins adds to runs what plugins made of a PR's newest commit. One
// that passed or asks the user something adds nothing: it is no approval.
func (s *Store) withRoundPlugins(ctx context.Context, runs map[domain.SessionID][]domain.CurrentHeadReviewRun, encodedIDs string) error {
	rows, err := s.qr.ListCurrentRoundPluginsBySessions(ctx, encodedIDs)
	if err != nil {
		return errors.Errorf("list current round plugins: %w", err)
	}
	type pluginOnPR struct{ prURL, plugin, event string }
	newest := map[pluginOnPR]gen.ListCurrentRoundPluginsBySessionsRow{}
	for _, row := range rows {
		newest[pluginOnPR{row.PRURL, row.PluginID, row.Event}] = row
	}
	for key, row := range newest {
		run := domain.CurrentHeadReviewRun{
			SessionID: row.SessionID, ProfileID: "plugin:" + key.plugin + ":" + key.event, PRURL: row.PRURL, ID: row.ID, CreatedAt: row.JoinedAt,
		}
		switch domain.NewRoundPluginStatus(domain.PluginWorkflowState(row.State), row.Released) {
		case domain.RoundPluginRunning:
			run.Status = domain.ReviewRunQueued
		case domain.RoundPluginChangesRequested:
			run.Status, run.Verdict = domain.ReviewRunCompleted, domain.VerdictChangesRequested
		case domain.RoundPluginFailed:
			run.Status = domain.ReviewRunCancelled
		default:
			continue
		}
		runs[row.SessionID] = append(runs[row.SessionID], run)
	}
	return nil
}
