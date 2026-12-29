package review

import (
	"context"
	"fmt"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// RefreshLocalReview captures the worker's newest changes for the review
// screen. Changes that reviewers are reading now stay as they are.
func (s *Service) RefreshLocalReview(ctx context.Context, id domain.SessionID) error {
	state, err := s.List(ctx, id)
	if err != nil || (state.Local != nil && state.Local.State == domain.LocalReviewReviewing) {
		return err
	}
	return s.CaptureLocalChanges(ctx, id)
}

// PublishLocalChanges tells the worker to publish its changes as pull requests
// because the person asked for it, whatever the reviewers said.
func (s *Service) PublishLocalChanges(ctx context.Context, id domain.SessionID) error {
	if s.local == nil || s.local.Message == nil {
		return errors.Errorf("%w: this worker's changes are not reviewed on this computer", ErrInvalid)
	}
	local, err := s.captureForReview(ctx, id)
	if err != nil {
		return err
	}
	if !local {
		return errors.Errorf("%w: this project reviews on the pull request; ask the worker to open one", ErrInvalid)
	}
	changes, err := s.local.Store.ListLocalChanges(ctx, id)
	if err != nil {
		return err
	}
	prs, err := s.local.Store.ListPRsBySession(ctx, id)
	if err != nil {
		return err
	}
	if err := s.local.Message(ctx, id, "Publish your changes now. "+publishMessage(changes, hasOpenPR(prs))+"\n\nPublish the code as it is now, without changing it first."); err != nil {
		return err
	}
	progress, err := s.local.Store.GetLocalReviewProgress(ctx, id)
	if err != nil {
		return err
	}
	progress.PublishedOn = domain.LocalChangesKey(changes)
	return s.local.Store.PutLocalReviewProgress(ctx, progress)
}

type localReviewer struct {
	url, profile string
	harness      domain.ReviewerHarness
}

func reviewerOf(run domain.ReviewRun) localReviewer {
	if run.ProfileID != "" {
		return localReviewer{url: run.PRURL, profile: run.ProfileID}
	}
	return localReviewer{url: run.PRURL, harness: run.Harness}
}

func (s *Service) addLocalComments(ctx context.Context, id domain.SessionID, changes []domain.LocalChange, review *domain.LocalReview) error {
	review.Comments = []domain.LocalReviewComment{}
	if s.rounds == nil {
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
	runs = slices.DeleteFunc(slices.Clone(runs), func(run domain.ReviewRun) bool {
		return !domain.IsLocalReview(run.PRURL) || run.Verdict == ""
	})
	slices.SortStableFunc(runs, func(a, b domain.ReviewRun) int { return a.CreatedAt.Compare(b.CreatedAt) })
	latest := map[localReviewer]domain.ReviewRun{}
	for _, run := range runs {
		latest[reviewerOf(run)] = run
		for i := range changes {
			if changes[i].URL() == run.PRURL && changes[i].HeadSHA != run.TargetSHA {
				review.Changes[i].ReviewedSHA = run.TargetSHA
			}
		}
	}
	number, seen := 1, map[string]string{}
	for _, run := range runs {
		if sha, ok := seen[run.PRURL]; ok && sha != run.TargetSHA {
			number++
			clear(seen)
		}
		seen[run.PRURL] = run.TargetSHA
		change := slices.IndexFunc(changes, func(c domain.LocalChange) bool { return c.URL() == run.PRURL })
		if run.Verdict != domain.VerdictChangesRequested || change < 0 {
			continue
		}
		state := localCommentState(run, latest[reviewerOf(run)], changes[change], rounds)
		findings := run.Findings
		if len(findings) == 0 {
			findings = []domain.ReviewFinding{{Body: run.Body}}
		}
		for i, finding := range findings {
			comment := domain.LocalReviewComment{
				ID: fmt.Sprintf("%s:%d", run.ID, i), RunID: run.ID, Review: number, URL: run.PRURL, Harness: run.Harness, ReviewerName: run.ReviewerName,
				Path: finding.Path, Line: finding.Line, Side: finding.Side, Body: finding.Body, State: state,
			}
			if comment.Path != "" && comment.Side != "LEFT" && run.TargetSHA != changes[change].HeadSHA && s.local.Lines != nil {
				move, err := s.local.Lines(ctx, id, changes[change].Repo, run.TargetSHA, changes[change].HeadSHA, comment.Path)
				if err != nil {
					comment.Line = 0
				} else {
					comment.Line = move(comment.Line)
				}
			}
			review.Comments = append(review.Comments, comment)
		}
	}
	if len(runs) > 0 {
		review.Round = number
	}
	if review.State == domain.LocalReviewReviewing || review.State == domain.LocalReviewIncomplete {
		if len(runs) == 0 || slices.ContainsFunc(changes, func(c domain.LocalChange) bool { return seen[c.URL()] != "" && seen[c.URL()] != c.HeadSHA }) {
			review.Round++
		}
	}
	slices.SortStableFunc(review.Comments, func(a, b domain.LocalReviewComment) int { return b.Review - a.Review })
	return nil
}

func localCommentState(run, latest domain.ReviewRun, change domain.LocalChange, rounds []domain.ReviewRound) domain.LocalReviewCommentState {
	switch {
	case latest.ID != run.ID && latest.Verdict == domain.VerdictApproved:
		return domain.LocalCommentFixed
	case latest.ID != run.ID:
		return domain.LocalCommentEarlier
	case run.TargetSHA != change.HeadSHA:
		return domain.LocalCommentChanged
	}
	delivered := slices.ContainsFunc(rounds, func(round domain.ReviewRound) bool {
		return round.DeliveredAt != nil && slices.ContainsFunc(round.Reviewers, func(entry domain.RoundReviewer) bool { return entry.RunID == run.ID })
	})
	if delivered && run.AutoInjectReview {
		return domain.LocalCommentSent
	}
	return domain.LocalCommentNotSent
}
