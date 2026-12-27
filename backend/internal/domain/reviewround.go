package domain

import "time"

// ReviewRoundStatus says whether a round still holds its worker's feedback.
type ReviewRoundStatus string

// Review round statuses.
const (
	ReviewRoundOpen  ReviewRoundStatus = "open"
	ReviewRoundEnded ReviewRoundStatus = "ended"
)

// ReviewRound is the set of reviews on one PR that must finish before its
// worker gets feedback.
type ReviewRound struct {
	ID        string    `json:"id"`
	SessionID SessionID `json:"-"`
	ProjectID ProjectID `json:"-"`
	PRURL     string    `json:"prUrl"`
	// TargetSHA is the newest commit the automatic reviewers have joined for.
	TargetSHA string            `json:"targetSha"`
	Status    ReviewRoundStatus `json:"status" enum:"open,ended"`
	StartedAt time.Time         `json:"startedAt"`
	EndedAt   *time.Time        `json:"endedAt,omitempty"`
	// DeliveredAt is when the worker got the round's feedback, or when the
	// round ended with nothing to send.
	DeliveredAt *time.Time      `json:"deliveredAt,omitempty"`
	Reviewers   []RoundReviewer `json:"reviewers"`
	// Plugins are the plugin workflows that take part in the round.
	Plugins []RoundPlugin `json:"plugins"`
}

// RoundPluginStatus is what a plugin workflow made of its round.
type RoundPluginStatus string

// Round plugin statuses. Only running holds the round open.
const (
	RoundPluginRunning RoundPluginStatus = "running"
	// RoundPluginAsking is an open workflow that no longer holds the round,
	// because it asked the user something.
	RoundPluginAsking           RoundPluginStatus = "asking"
	RoundPluginPassed           RoundPluginStatus = "passed"
	RoundPluginChangesRequested RoundPluginStatus = "changes_requested"
	RoundPluginFailed           RoundPluginStatus = "failed"
	RoundPluginCancelled        RoundPluginStatus = "cancelled"
)

// NewRoundPluginStatus derives the status from the workflow. released means it
// stopped holding the round.
func NewRoundPluginStatus(state PluginWorkflowState, released bool) RoundPluginStatus {
	switch state {
	case PluginWorkflowPassed:
		return RoundPluginPassed
	case PluginWorkflowSentBack:
		return RoundPluginChangesRequested
	case PluginWorkflowFailed:
		return RoundPluginFailed
	case PluginWorkflowCancelled:
		return RoundPluginCancelled
	default:
		if released {
			return RoundPluginAsking
		}
		return RoundPluginRunning
	}
}

// RoundPlugin is a plugin workflow's place in a round.
type RoundPlugin struct {
	WorkflowID string            `json:"workflowId"`
	PluginID   PluginID          `json:"pluginId"`
	Name       string            `json:"name"`
	Status     RoundPluginStatus `json:"status" enum:"running,asking,passed,changes_requested,failed,cancelled"`
	// Detail says why the workflow failed.
	Detail string `json:"detail,omitempty"`
	// TargetSHA is the commit the workflow is about.
	TargetSHA string    `json:"targetSha"`
	JoinedAt  time.Time `json:"joinedAt"`

	// Released means the workflow stopped holding the round.
	Released bool   `json:"-"`
	Event    string `json:"-"`
	// Message is what the workflow sends the worker back with.
	Message string `json:"-"`
}

// NudgeKey names the message of a workflow that sends its worker back.
func (p RoundPlugin) NudgeKey(prURL string) string {
	return "plugin:" + prURL + ":" + p.WorkflowID
}

// RoundReviewerStatus is where one reviewer of a round stands.
type RoundReviewerStatus string

// Round reviewer statuses. waiting and running hold the round open.
const (
	RoundReviewerWaiting          RoundReviewerStatus = "waiting"
	RoundReviewerRunning          RoundReviewerStatus = "running"
	RoundReviewerApproved         RoundReviewerStatus = "approved"
	RoundReviewerChangesRequested RoundReviewerStatus = "changes_requested"
	RoundReviewerFailed           RoundReviewerStatus = "failed"
	RoundReviewerSkipped          RoundReviewerStatus = "skipped"
	RoundReviewerCancelled        RoundReviewerStatus = "cancelled"
)

// Pending reports whether the reviewer still holds its round open.
func (s RoundReviewerStatus) Pending() bool {
	return s == RoundReviewerWaiting || s == RoundReviewerRunning
}

// Missing reports whether the reviewer ended without giving a review.
func (s RoundReviewerStatus) Missing() bool {
	return s == RoundReviewerFailed || s == RoundReviewerSkipped || s == RoundReviewerCancelled
}

// RoundReviewer is one reviewer's place in a round, waiting or not.
type RoundReviewer struct {
	ID        string    `json:"id"`
	RoundID   string    `json:"-"`
	SessionID SessionID `json:"-"`
	ProjectID ProjectID `json:"-"`
	PRURL     string    `json:"-"`
	// ProfileID names the custom reviewer; empty means the built-in reviewer.
	ProfileID string `json:"profileId,omitempty"`
	// Name is the custom reviewer's name, empty for the built-in reviewer.
	Name          string              `json:"name,omitempty"`
	Harness       ReviewerHarness     `json:"harness,omitempty"`
	TriggerSource ReviewTriggerSource `json:"triggerSource" enum:"manual,agent,auto"`
	Status        RoundReviewerStatus `json:"status" enum:"waiting,running,approved,changes_requested,failed,skipped,cancelled"`
	// Reason is why the latest attempt failed.
	Reason ReviewFailureReason `json:"reason,omitempty" enum:"preflight_failed,launch_failed,never_started,exited_during_launch,turn_ended_without_submit,process_exited,timed_out,daemon_restarted,cancel_unconfirmed,test_environment_failed,rate_limited"`
	// Detail explains Reason in one line a person can act on.
	Detail string `json:"detail,omitempty"`
	// TargetSHA is the commit under review, or the one it will review.
	TargetSHA string `json:"targetSha"`
	RunID     string `json:"runId,omitempty"`
	// Retries counts the automatic retries used, at most one.
	Retries int `json:"retries,omitempty"`
	// RetryAt is when a rate-limited reviewer may start again.
	RetryAt *time.Time `json:"retryAt,omitempty"`
	// QueuePosition is the place in the project's line, from 1, while waiting.
	QueuePosition int        `json:"queuePosition,omitempty"`
	QueuedAt      time.Time  `json:"queuedAt"`
	StartedAt     *time.Time `json:"startedAt,omitempty"`
	EndedAt       *time.Time `json:"endedAt,omitempty"`

	Request RoundReviewRequest `json:"-"`
}

// MaxRoundReviewerRetries is how often a failed review is retried in a round.
const MaxRoundReviewerRetries = 1

// RoundReviewRequest is what a waiting review needs to start later.
type RoundReviewRequest struct {
	Harness            ReviewerHarness       `json:"harness,omitempty"`
	Config             AgentConfig           `json:"config,omitzero"`
	InterfaceMode      ReviewerInterfaceMode `json:"interfaceMode,omitempty"`
	RequesterSessionID SessionID             `json:"requesterSessionId,omitempty"`
}

// CombinedReviewState is one PR's verdict across every reviewer of its newest
// commit. It is Orchestrator's own state, never a provider approval.
type CombinedReviewState string

// Combined review states.
const (
	CombinedReviewReviewing        CombinedReviewState = "reviewing"
	CombinedReviewChangesRequested CombinedReviewState = "changes_requested"
	CombinedReviewIncomplete       CombinedReviewState = "incomplete"
	CombinedReviewApproved         CombinedReviewState = "approved"
	CombinedReviewNotReviewed      CombinedReviewState = "not_reviewed"
)

// CombinedReview is the combined verdict with the numbers behind it.
type CombinedReview struct {
	State CombinedReviewState `json:"state" enum:"reviewing,changes_requested,incomplete,approved,not_reviewed"`
	Done  int                 `json:"done"`
	Total int                 `json:"total"`
	// Missing names the reviewers that failed, were skipped or were cancelled.
	Missing []string `json:"missing,omitempty"`
}

// HeldFeedbackKind is the kind of feedback a round holds back.
type HeldFeedbackKind string

// Held feedback kinds, in the order they are sent.
const (
	HeldFeedbackMergeConflict HeldFeedbackKind = "merge_conflict"
	HeldFeedbackCIFailure     HeldFeedbackKind = "ci_failure"
	HeldFeedbackReview        HeldFeedbackKind = "review_finding"
	HeldFeedbackComment       HeldFeedbackKind = "comment"
)

// HeldFeedback is one item waiting for the worker's rounds to end.
type HeldFeedback struct {
	PRURL string           `json:"prUrl"`
	Kind  HeldFeedbackKind `json:"kind" enum:"merge_conflict,ci_failure,review_finding,comment"`
	Text  string           `json:"text"`
}

// HeldNudge is one feedback message a round holds back, as it will be sent.
type HeldNudge struct {
	PRURL       string    `json:"prUrl"`
	PRIdent     string    `json:"prIdent"`
	Key         string    `json:"key"`
	Signature   string    `json:"signature"`
	Text        string    `json:"text"`
	MaxAttempts int       `json:"maxAttempts,omitempty"`
	Urgent      bool      `json:"urgent,omitempty"`
	ThreadID    string    `json:"threadId,omitempty"`
	Kind        string    `json:"kind,omitempty"`
	EventAt     time.Time `json:"eventAt,omitzero"`
	ObservedAt  time.Time `json:"observedAt,omitzero"`
	Trigger     string    `json:"trigger,omitempty"`
}

// WorkerReviewer is one reviewer of one worker.
type WorkerReviewer struct {
	SessionID SessionID
	ReviewerKey
}

// Key identifies the reviewer behind r.
func (r RoundReviewer) Key() ReviewerKey {
	return ReviewerKey{Harness: r.Harness, ProfileID: r.ProfileID}
}
