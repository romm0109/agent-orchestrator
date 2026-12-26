package review

import (
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// DefaultReviewerName is what people see for the built-in reviewer.
const DefaultReviewerName = "Default reviewer"

type reviewerStanding struct {
	name     string
	pending  bool
	verdict  domain.ReviewVerdict
	verdicts time.Time
}

// Combine sets each PR's combined verdict from every reviewer of its newest
// commit. A reviewer's latest verdict stands when a later attempt gave none.
func Combine(reviews []PRReviewState, runs []domain.ReviewRun, rounds []domain.ReviewRound) {
	for i := range reviews {
		reviews[i].Combined = combinedReview(reviews[i].PRURL, reviews[i].TargetSHA, runs, rounds)
	}
}

func combinedReview(prURL, head string, runs []domain.ReviewRun, rounds []domain.ReviewRound) domain.CombinedReview {
	var order []domain.ReviewerKey
	standings := map[domain.ReviewerKey]*reviewerStanding{}
	standing := func(key domain.ReviewerKey, name string) *reviewerStanding {
		if key.ProfileID != "" {
			key.Harness = ""
		}
		if standings[key] == nil {
			standings[key] = &reviewerStanding{}
			order = append(order, key)
		}
		if name == "" {
			name = DefaultReviewerName
		}
		standings[key].name = name
		return standings[key]
	}
	joining := false
	for _, round := range rounds {
		if round.PRURL != prURL {
			continue
		}
		joining = joining || (round.Status == domain.ReviewRoundOpen && round.TargetSHA != head)
		for _, r := range round.Reviewers {
			if r.TargetSHA == head || r.Status == domain.RoundReviewerWaiting {
				s := standing(r.Key(), r.Name)
				s.pending = s.pending || r.Status.Pending()
			}
		}
	}
	for _, run := range runs {
		if run.PRURL != prURL || run.TargetSHA != head || head == "" || run.Status == domain.ReviewRunSuperseded {
			continue
		}
		s := standing(run.Key(), run.ReviewerName)
		s.pending = s.pending || run.Status.IsActive()
		if run.Verdict.Valid() && !run.CreatedAt.Before(s.verdicts) {
			s.verdict, s.verdicts = run.Verdict, run.CreatedAt
		}
	}
	combined := domain.CombinedReview{State: domain.CombinedReviewApproved, Total: len(order)}
	changes := false
	for _, key := range order {
		s := standings[key]
		switch {
		case s.pending:
			joining = true
			continue
		case s.verdict == domain.VerdictChangesRequested:
			changes = true
		case s.verdict != domain.VerdictApproved:
			combined.Missing = append(combined.Missing, s.name)
		}
		combined.Done++
	}
	switch {
	case joining:
		combined.State = domain.CombinedReviewReviewing
	case changes:
		combined.State = domain.CombinedReviewChangesRequested
	case len(combined.Missing) > 0:
		combined.State = domain.CombinedReviewIncomplete
	case len(order) == 0:
		combined.State = domain.CombinedReviewNotReviewed
	}
	return combined
}
