package review

import (
	"testing"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	reviewcore "github.com/aoagents/agent-orchestrator/backend/internal/review"
)

func TestLocalStateNeedsEveryRepositoryApproved(t *testing.T) {
	changes := []domain.LocalChange{{SessionID: "app-1", Repo: "web", HeadSHA: "a"}, {SessionID: "app-1", Repo: "api", HeadSHA: "b"}}
	worker := domain.SessionRecord{AutoReviewEnabled: true}
	stuck := domain.LocalReviewProgress{Fixes: domain.ProjectConfig{}.ReviewLimitOrDefault() - 1, StuckOn: domain.LocalChangesKey(changes)}
	granted := stuck
	granted.Granted = true
	tests := []struct {
		name     string
		web, api domain.CombinedReviewState
		progress domain.LocalReviewProgress
		want     domain.LocalReviewState
	}{
		{"all approved", domain.CombinedReviewApproved, domain.CombinedReviewApproved, domain.LocalReviewProgress{}, domain.LocalReviewApproved},
		{"one not reviewed", domain.CombinedReviewApproved, domain.CombinedReviewNotReviewed, domain.LocalReviewProgress{}, domain.LocalReviewNotReviewed},
		{"one failed", domain.CombinedReviewApproved, domain.CombinedReviewIncomplete, domain.LocalReviewProgress{}, domain.LocalReviewIncomplete},
		{"at the limit", domain.CombinedReviewApproved, domain.CombinedReviewChangesRequested, stuck, domain.LocalReviewStuck},
		{"another round allowed", domain.CombinedReviewApproved, domain.CombinedReviewChangesRequested, granted, domain.LocalReviewChangesRequested},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			reviews := []reviewcore.PRReviewState{
				{PRURL: changes[0].URL(), Combined: domain.CombinedReview{State: tt.web}},
				{PRURL: changes[1].URL(), Combined: domain.CombinedReview{State: tt.api}},
			}
			if got := localState(changes, reviews, tt.progress, worker, domain.ProjectConfig{}); got != tt.want {
				t.Fatalf("state = %s, want %s", got, tt.want)
			}
		})
	}
}
