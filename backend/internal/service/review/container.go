package review

import (
	"context"
	"net/url"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
)

// ContainerReview is a review that a reviewer without a GitHub login wrote.
type ContainerReview struct {
	Endpoint  string
	Event     string
	CommitSHA string
	Body      string
	Comments  []ports.SCMReviewComment
}

// ContainerReviewer finds the review that a reviewer's container was made for.
func (s *Service) ContainerReviewer(container domain.SessionID) (reviewcore.ContainerReviewer, bool, error) {
	return s.engine.ContainerReviewer(container)
}

// PostContainerReview posts the review of a reviewer in a container, only to
// the pull request and commit it was started for.
func (s *Service) PostContainerReview(ctx context.Context, reviewer reviewcore.ContainerReviewer, review ContainerReview) (string, error) {
	if s.poster == nil {
		return "", errors.Errorf("%w: no GitHub account is connected to post the review", ErrInvalid)
	}
	run, ok, err := s.store.GetReviewRun(ctx, reviewer.RunID)
	if err != nil {
		return "", err
	}
	if !ok || !run.Status.IsActive() {
		return "", errors.Errorf("%w: review run %q is not active; skip this task", ErrInvalid, reviewer.RunID)
	}
	liveTest, err := s.isLiveTestRun(run.ID)
	if err != nil {
		return "", err
	}
	if liveTest {
		return "", errors.Errorf("%w: submit a live test with --report-json; Orchestrator posts it", ErrInvalid)
	}
	if review.Event != "COMMENT" {
		return "", errors.Errorf("%w: expected a GitHub COMMENT review", ErrInvalid)
	}
	prs, err := s.store.ListPRsBySession(ctx, run.SessionID)
	if err != nil {
		return "", err
	}
	for _, pr := range prs {
		if pr.URL != run.PRURL {
			continue
		}
		if !reviewEndpointOf(pr.URL, review.Endpoint) || !strings.EqualFold(review.CommitSHA, run.TargetSHA) {
			return "", errors.Errorf("%w: the review does not match the pull request and commit of run %q", ErrInvalid, run.ID)
		}
		ref, err := reviewRequestRef(pr)
		if err != nil {
			return "", err
		}
		body := review.Body
		if marker := domain.ReviewRunMarker(run.ID); !strings.Contains(body, marker) {
			body = strings.TrimSpace(body + "\n\n" + marker)
		}
		id, err := s.poster.PostReview(ctx, ports.SCMReviewPostRequest{PR: ref, CommitSHA: run.TargetSHA, Body: body, Comments: review.Comments})
		if errors.Is(err, ports.ErrSCMRejected) {
			return "", errors.Errorf("%w: GitHub refused the review, so nothing was posted. Check that every path and line is in the pull request's diff: %w", ErrInvalid, err)
		}
		return id, err
	}
	return "", errors.Errorf("%w: pull request %s is no longer tracked", ErrNotFound, run.PRURL)
}

func reviewEndpointOf(prURL, endpoint string) bool {
	parsed, err := url.Parse(prURL)
	parts := strings.Split(strings.Trim(endpoint, "/"), "/")
	return err == nil && len(parts) == 6 && parts[0] == "repos" && parts[3] == "pulls" && parts[5] == "reviews" &&
		strings.EqualFold(strings.Trim(parsed.Path, "/"), parts[1]+"/"+parts[2]+"/pull/"+parts[4])
}
