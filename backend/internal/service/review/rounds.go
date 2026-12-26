package review

import (
	"context"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

func (s *Service) SkipReviewer(ctx context.Context, workerID domain.SessionID, reviewer, prURL string) error {
	return errors.New("rounds: not implemented")
}
func (s *Service) RetryReviewers(ctx context.Context, workerID domain.SessionID, reviewer, prURL string) error {
	return errors.New("rounds: not implemented")
}
func (s *Service) ReleaseFeedback(ctx context.Context, workerID domain.SessionID) error {
	return errors.New("rounds: not implemented")
}
