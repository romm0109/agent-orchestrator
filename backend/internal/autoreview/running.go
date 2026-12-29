package autoreview

import (
	"context"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// recentActivity keeps turning automatic review on from reviewing every old
// task that is still open.
const recentActivity = 24 * time.Hour

type sessionSwitch interface {
	ListLiveSessions(context.Context) ([]domain.SessionRecord, error)
	SetSessionAutoReview(ctx context.Context, id domain.SessionID, enabled bool, updatedAt time.Time) (bool, error)
}

// EnableForRunningWorkers applies a project's newly automatic reviews to the
// workers it already has. Workers that only review someone else's pull request
// take no feedback, and stay out.
func EnableForRunningWorkers(ctx context.Context, store any, project domain.ProjectID, now time.Time) error {
	sessions, ok := store.(sessionSwitch)
	if !ok || project == "" {
		return nil
	}
	live, err := sessions.ListLiveSessions(ctx)
	if err != nil {
		return err
	}
	for i := range live {
		rec := &live[i]
		if rec.ProjectID != project || rec.Kind != domain.KindWorker || rec.AutoReviewEnabled || !rec.AutoInjectReview || now.Sub(rec.Activity.LastActivityAt) > recentActivity {
			continue
		}
		if _, err := sessions.SetSessionAutoReview(ctx, rec.ID, true, now); err != nil {
			return err
		}
	}
	return nil
}
