package lifecycle

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

const (
	localFindingClosing = "\n\nFix what it asks for. The changes stay on this computer: do not push them and do not open or update a pull request. PullCrew or the user tells you when to publish them."
	holdPushNote        = "\n\nDo not push the fix yet, whatever this message says about pushing. PullCrew's reviewers check it on this computer first, and PullCrew tells you when to push."
)

// localReviewStore is optional on the lifecycle store, like reviewRoundStore.
type localReviewStore interface {
	GetProject(ctx context.Context, id string) (domain.ProjectRecord, bool, error)
	ListLocalChanges(ctx context.Context, id domain.SessionID) ([]domain.LocalChange, error)
	GetLocalReviewProgress(ctx context.Context, id domain.SessionID) (domain.LocalReviewProgress, error)
	PutLocalReviewProgress(ctx context.Context, p domain.LocalReviewProgress) error
}

// reviewTarget returns what a round is about: its pull request, or the worker's local changes.
func (m *Manager) reviewTarget(ctx context.Context, round domain.ReviewRound) (domain.PullRequest, bool, error) {
	store, ok := m.store.(localReviewStore)
	if !ok || !domain.IsLocalReview(round.PRURL) {
		return m.store.GetPR(ctx, round.PRURL)
	}
	changes, err := store.ListLocalChanges(ctx, round.SessionID)
	if err != nil {
		return domain.PullRequest{}, false, err
	}
	for _, change := range changes {
		if change.URL() == round.PRURL {
			return change.PullRequest(), true, nil
		}
	}
	return domain.PullRequest{}, false, nil
}

func asksForLocalFixes(round domain.ReviewRound) bool {
	return domain.IsLocalReview(round.PRURL) && slices.ContainsFunc(round.Reviewers, func(r domain.RoundReviewer) bool {
		return r.Status == domain.RoundReviewerChangesRequested
	})
}

// withoutStuckReviews leaves out local reviews that reached the project's limit:
// the person decides whether the worker gets them.
func (m *Manager) withoutStuckReviews(ctx context.Context, rec domain.SessionRecord, rounds []domain.ReviewRound) ([]domain.ReviewRound, error) {
	store, ok := m.store.(localReviewStore)
	if !ok || !slices.ContainsFunc(rounds, asksForLocalFixes) {
		return rounds, nil
	}
	project, found, err := store.GetProject(ctx, string(rec.ProjectID))
	if err != nil || !found {
		return rounds, err
	}
	progress, err := store.GetLocalReviewProgress(ctx, rec.ID)
	if err != nil || !progress.AtReviewLimit(rec, project.Config) {
		return rounds, err
	}
	return slices.DeleteFunc(slices.Clone(rounds), func(round domain.ReviewRound) bool { return domain.IsLocalReview(round.PRURL) }), nil
}

// countLocalFixes counts a review whose comments went to the worker, and uses up a granted extra one.
func (m *Manager) countLocalFixes(ctx context.Context, id domain.SessionID, rounds []domain.ReviewRound) error {
	store, ok := m.store.(localReviewStore)
	if !ok || !slices.ContainsFunc(rounds, asksForLocalFixes) {
		return nil
	}
	progress, err := store.GetLocalReviewProgress(ctx, id)
	if err != nil {
		return err
	}
	progress.Fixes++
	progress.Granted = false
	return store.PutLocalReviewProgress(ctx, progress)
}

// holdPushes tells a worker whose changes are reviewed on this computer not to
// push what a pull request's checks and comments ask for before that review.
func (m *Manager) holdPushes(ctx context.Context, rec domain.SessionRecord, prs []prBatch) error {
	store, ok := m.store.(localReviewStore)
	if !ok || len(prs) == 0 || !rec.AutoReviewEnabled || rec.ProjectID == "" {
		return nil
	}
	project, found, err := store.GetProject(ctx, string(rec.ProjectID))
	if err != nil || !found || !project.ReviewsLocally(rec) {
		return err
	}
	for i := range prs {
		if domain.IsLocalReview(prs[i].url) {
			continue
		}
		for j := range prs[i].nudges {
			if n := &prs[i].nudges[j]; strings.Contains(n.msg, "push") && !strings.HasSuffix(n.msg, holdPushNote) {
				n.msg += holdPushNote
			}
		}
	}
	return nil
}

func formatLocalFindingMessage(run domain.ReviewRun, pr domain.PullRequest) string {
	name := domain.SanitizeControlChars(run.ReviewerName)
	if name == "" {
		name = "PullCrew's reviewer"
	}
	var msg strings.Builder
	fmt.Fprintf(&msg, "%s reviewed your changes on this computer and asks for fixes.", name)
	if pr.Repo != domain.RootWorkspaceRepoName {
		fmt.Fprintf(&msg, "\nRepository: %s", domain.SanitizeControlChars(pr.Repo))
	}
	if run.TargetSHA != pr.HeadSHA {
		msg.WriteString("\nYou changed the code since it looked, so check that each point still applies.")
	}
	fmt.Fprintf(&msg, "\n\n%s", strings.TrimSpace(domain.SanitizeControlChars(run.Body)))
	for i, finding := range run.Findings {
		if i == 0 {
			msg.WriteString("\n\nComments on lines:")
		}
		side := ""
		if finding.Side == "LEFT" {
			side = " (a removed line)"
		}
		fmt.Fprintf(&msg, "\n\n%d. %s:%d%s\n%s", i+1, domain.SanitizeControlChars(finding.Path), finding.Line, side, strings.TrimSpace(domain.SanitizeControlChars(finding.Body)))
	}
	msg.WriteString(localFindingClosing)
	return msg.String()
}
