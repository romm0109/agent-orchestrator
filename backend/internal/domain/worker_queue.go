package domain

import "time"

// WorkerQueueKind says what a project's worker limit is holding.
type WorkerQueueKind string

const (
	// WorkerQueueStart is a worker that has not launched yet.
	WorkerQueueStart WorkerQueueKind = "start"
	// WorkerQueueMessage is automatic input for an idle worker.
	WorkerQueueMessage WorkerQueueKind = "message"
)

// WorkerQueueItem is one session's durable place in its project's queue.
type WorkerQueueItem struct {
	Seq       int64
	SessionID SessionID
	ProjectID ProjectID
	Kind      WorkerQueueKind
	Payload   string
	// Failed marks a start that was tried and did not succeed: it holds no
	// place in line and is kept only so the user can retry it.
	Failed     bool
	EnqueuedAt time.Time
}

// WorkerQueueStatus is what clients show for a session the limit is holding.
type WorkerQueueStatus struct {
	Kind WorkerQueueKind `json:"kind" enum:"start,message" description:"start: the worker has not launched yet. message: an idle worker has automatic messages waiting."`
	// Position counts from 1, the next to go in this project.
	Position int       `json:"position"`
	Since    time.Time `json:"since"`
}
