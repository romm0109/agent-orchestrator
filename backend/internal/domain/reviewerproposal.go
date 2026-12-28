package domain

import "time"

// ReviewerProposalState says whether the user answered a proposal.
type ReviewerProposalState string

// Reviewer proposal states.
const (
	ReviewerProposalPending  ReviewerProposalState = "pending"
	ReviewerProposalApproved ReviewerProposalState = "approved"
	ReviewerProposalDeclined ReviewerProposalState = "declined"
)

// ReviewerChangeAction is what a change does to a custom reviewer.
type ReviewerChangeAction string

// Reviewer change actions.
const (
	ReviewerChangeCreate ReviewerChangeAction = "create"
	ReviewerChangeUpdate ReviewerChangeAction = "update"
	ReviewerChangeDelete ReviewerChangeAction = "delete"
	// ReviewerChangeProject turns a reviewer on or off in a project, or changes
	// when it runs there.
	ReviewerChangeProject ReviewerChangeAction = "project"
)

// ReviewerChange is one edit to the custom reviewers, by the user or proposed
// by an agent.
type ReviewerChange struct {
	Action ReviewerChangeAction `json:"action"`
	// ProjectID owns a created reviewer (empty for a global one), or is the
	// project a ReviewerChangeProject applies to.
	ProjectID ProjectID `json:"projectId,omitempty"`
	// Before is the reviewer as it was when the change was asked for.
	Before *ReviewerProfile `json:"before,omitempty"`
	// After is the reviewer to save.
	After   *ReviewerProfile `json:"after,omitempty"`
	Enabled bool             `json:"enabled,omitempty"`
	Mode    ReviewerMode     `json:"mode,omitempty"`
}

// ReviewerProposal is a change an agent asked for that waits for the user.
type ReviewerProposal struct {
	ID        string
	SessionID SessionID
	ProjectID ProjectID
	Change    ReviewerChange
	State     ReviewerProposalState
	// ReviewerID is the reviewer an approved proposal saved.
	ReviewerID string
	CreatedAt  time.Time
}
