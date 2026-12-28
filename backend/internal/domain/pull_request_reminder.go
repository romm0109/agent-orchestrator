package domain

import "time"

// PullRequestReminder is what a worker that finished without a pull request was told.
type PullRequestReminder struct {
	SessionID  SessionID
	RemindedAt time.Time
	// NotifiedAt is when the user was told that the reminder led to no pull request.
	NotifiedAt time.Time
	// SkippedAt is when the worker said its changes need no pull request.
	SkippedAt time.Time
	// Changes identifies the work the last reminder or notification was about.
	Changes string
}

// UnpublishedWork is a worker's changes that no pull request covers.
type UnpublishedWork struct {
	// Repos names the repositories; a project with one repository has one empty name.
	Repos []string
	// Changes identifies the work, so the same work is not brought up twice.
	Changes string
}
