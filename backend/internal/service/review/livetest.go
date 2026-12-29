package review

import (
	"context"
	"log/slog"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
)

// WithReviewPoster lets the service post a live tester's review.
func WithReviewPoster(poster ports.SCMReviewPoster) Option {
	return func(s *Service) { s.poster = poster }
}

// CapabilitySupport reports which optional permissions harness can enforce.
func (s *Service) CapabilitySupport(harness domain.ReviewerHarness) ports.ReviewerCapabilitySupport {
	return s.engine.CapabilitySupport(harness)
}

func (s *Service) isLiveTestRun(runID string) (bool, error) {
	if s.engine == nil {
		return false, nil
	}
	return s.engine.IsLiveTestRun(runID)
}

func (s *Service) submitLiveTest(ctx context.Context, workerID domain.SessionID, runID string, report domain.LiveTestReport) (domain.ReviewRun, error) {
	if err := report.Validate(); err != nil {
		return domain.ReviewRun{}, errors.Errorf("%w: live test report: %w", ErrInvalid, err)
	}
	// One at a time, so a repeated submit never posts the review twice.
	s.liveTestMu.Lock()
	defer s.liveTestMu.Unlock()
	run, ok, err := s.store.GetReviewRun(ctx, runID)
	if err != nil {
		return domain.ReviewRun{}, err
	}
	if !ok {
		return domain.ReviewRun{}, errors.Errorf("%w: review run %q", ErrNotFound, runID)
	}
	if run.SessionID != workerID {
		return domain.ReviewRun{}, errors.Errorf("%w: review run %q does not belong to worker %q", ErrInvalid, runID, workerID)
	}
	if report.EnvironmentFailure != "" {
		return s.failLiveTest(ctx, run, report)
	}
	result := SubmittedReview{RunID: runID, Verdict: report.Verdict(), Body: report.Markdown(run.TargetSHA), LiveTest: &report}
	if run.Status == domain.ReviewRunLaunching || run.Status == domain.ReviewRunRunning {
		if domain.IsLocalReview(run.PRURL) {
			result.Findings = liveTestFindings(report)
		} else if result.GithubReviewID, err = s.postLiveTest(ctx, run, report, result.Body); err != nil {
			return domain.ReviewRun{}, err
		}
	}
	return s.submitOne(ctx, workerID, result)
}

func liveTestFindings(report domain.LiveTestReport) []domain.ReviewFinding {
	var findings []domain.ReviewFinding
	for _, finding := range report.Findings {
		if finding.Path != "" {
			findings = append(findings, domain.ReviewFinding{Path: finding.Path, Line: finding.Line, Side: finding.Side, Body: finding.Markdown()})
		}
	}
	return findings
}

func (s *Service) failLiveTest(ctx context.Context, run domain.ReviewRun, report domain.LiveTestReport) (domain.ReviewRun, error) {
	body := report.EnvironmentFailure + "\n\n" + report.Summary
	if run.Status == domain.ReviewRunFailed && run.FailureReason == domain.ReviewFailureTestEnvironmentFailed {
		return run, nil
	}
	now := s.clock()
	moved, err := s.store.TransitionReviewRun(ctx, run.ID, []domain.ReviewRunStatus{domain.ReviewRunLaunching, domain.ReviewRunRunning}, domain.ReviewRunFailed,
		domain.ReviewRunPatch{FailureReason: domain.ReviewFailureTestEnvironmentFailed, Body: &body, EndedAt: &now})
	if err != nil {
		return domain.ReviewRun{}, err
	}
	if !moved {
		return domain.ReviewRun{}, errors.Errorf("%w: review run %q is not running", errRunSuperseded, run.ID)
	}
	run.Status, run.FailureReason, run.Body, run.EndedAt = domain.ReviewRunFailed, domain.ReviewFailureTestEnvironmentFailed, body, &now
	return run, nil
}

// postLiveTest posts the review. A refused review goes back to the tester to
// correct; any other failure still lets the result be recorded, as it is when
// a reviewer cannot post its own review.
func (s *Service) postLiveTest(ctx context.Context, run domain.ReviewRun, report domain.LiveTestReport, body string) (string, error) {
	if s.poster == nil {
		return "", errors.Errorf("%w: no provider account is connected to post the review", ErrInvalid)
	}
	prs, err := s.store.ListPRsBySession(ctx, run.SessionID)
	if err != nil {
		return "", err
	}
	for _, pr := range prs {
		if pr.URL != run.PRURL {
			continue
		}
		ref, err := reviewRequestRef(pr)
		if err != nil {
			return "", err
		}
		request := ports.SCMReviewPostRequest{PR: ref, CommitSHA: run.TargetSHA, Body: body + "\n" + domain.ReviewRunMarker(run.ID)}
		for _, finding := range report.Findings {
			if finding.Path == "" {
				continue
			}
			side := finding.Side
			if side == "" {
				side = "RIGHT"
			}
			request.Comments = append(request.Comments, ports.SCMReviewComment{Path: finding.Path, Line: finding.Line, Side: side, Body: finding.Markdown()})
		}
		id, err := s.poster.PostReview(ctx, request)
		if errors.Is(err, ports.ErrSCMRejected) {
			return "", errors.Errorf("%w: the review was refused, so nothing was posted. Check that every path and line is in the pull request's diff, then submit again: %w", ErrInvalid, err)
		}
		if err != nil {
			slog.Default().WarnContext(ctx, "post live test review", "run", run.ID, "err", err)
			return "", nil
		}
		return id, nil
	}
	return "", errors.Errorf("%w: pull request %s is no longer tracked for worker %q", ErrNotFound, run.PRURL, run.SessionID)
}
