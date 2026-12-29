package domain

import "time"

// WorkerQuestion is what a worker that stopped was last asked, and what came of it.
type WorkerQuestion struct {
	SessionID SessionID
	// AskedAt is when the worker was last asked whether it is done, stuck or waiting.
	AskedAt time.Time
	// Waits counts the times it was asked again because a wait it reported was over.
	Waits int
	// SettledAt is the end of the worker's last turn that needs no more questions.
	SettledAt time.Time
	// RemindedAt is when a done worker was told that its pull request is missing.
	RemindedAt time.Time
	// NotifiedAt is when the user was told that there is still no pull request.
	NotifiedAt time.Time
	// SkippedAt is when the worker said its changes need no pull request.
	SkippedAt time.Time
	// Changes identifies the unpublished work the worker was last asked about.
	Changes string
}

// UnpublishedWork is a worker's changes that no pull request covers.
type UnpublishedWork struct {
	// Repos names the repositories; a project with one repository has one empty name.
	Repos []string
	// Changes identifies the work, so the same work is not brought up twice.
	Changes string
}
