package domain

import (
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// DefaultReviewTimeLimitMinutes is how long one review pass may run unless its
// reviewer sets another limit.
const DefaultReviewTimeLimitMinutes = 60

// ErrDuplicateReviewerName is returned when a reviewer with the same name
// already exists in the same project, or among the global reviewers.
var ErrDuplicateReviewerName = errors.New("domain: reviewer name already exists")

// ReviewerProfile is a custom reviewer. An empty ProjectID makes it global.
type ReviewerProfile struct {
	ID               string
	ProjectID        ProjectID
	Name             string
	Instructions     string
	Harness          ReviewerHarness
	AgentConfig      AgentConfig
	Capabilities     ReviewerCapabilities
	TimeLimitMinutes int
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// ReviewerMode says when a reviewer runs in a project.
type ReviewerMode string

// Reviewer modes.
const (
	ReviewerModeOnDemand  ReviewerMode = "on_demand"
	ReviewerModeAutomatic ReviewerMode = "automatic"
)

// ReviewerKey identifies one reviewer of a worker. An empty ProfileID is the
// built-in reviewer.
type ReviewerKey struct {
	Harness   ReviewerHarness
	ProfileID string
}

// Key identifies the reviewer that owns r.
func (r Review) Key() ReviewerKey { return ReviewerKey{Harness: r.Harness, ProfileID: r.ProfileID} }

// Key identifies the reviewer that ran r.
func (r ReviewRun) Key() ReviewerKey {
	return ReviewerKey{Harness: r.Harness, ProfileID: r.ProfileID}
}
