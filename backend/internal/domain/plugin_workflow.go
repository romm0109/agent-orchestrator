package domain

import (
	"encoding/json"
	"strings"
	"time"
)

// PluginWorkflowState is how far one run of a plugin's event function got.
type PluginWorkflowState string

// The states of a plugin workflow. Only an open one can change.
const (
	PluginWorkflowOpen      PluginWorkflowState = "open"
	PluginWorkflowPassed    PluginWorkflowState = "passed"
	PluginWorkflowSentBack  PluginWorkflowState = "sent_back"
	PluginWorkflowFailed    PluginWorkflowState = "failed"
	PluginWorkflowCancelled PluginWorkflowState = "cancelled"
)

// PluginStepState is how far one step of a workflow got.
type PluginStepState string

// The states of a workflow step. A done or failed step is never run again.
const (
	PluginStepRunning PluginStepState = "running"
	// PluginStepWaiting is a question the user has not answered.
	PluginStepWaiting PluginStepState = "waiting"
	PluginStepDone    PluginStepState = "done"
	PluginStepFailed  PluginStepState = "failed"
	// PluginStepStopped is a step that was cut off because its workflow ended.
	PluginStepStopped PluginStepState = "stopped"
)

// PluginWorkflow is one plugin reacting to one event of one worker.
type PluginWorkflow struct {
	ID       string
	PluginID PluginID
	// CodeHash is the approved code it belongs to.
	CodeHash  string
	SessionID SessionID
	ProjectID ProjectID
	Event     string
	Data      json.RawMessage
	// TurnAt is when the finished turn started, for worker.finished.
	TurnAt    time.Time
	State     PluginWorkflowState
	Reason    string
	CreatedAt time.Time
	RetriedAt time.Time
	EndedAt   time.Time
	Steps     []PluginStep
}

// PluginStep is one named step of a workflow with its saved result.
type PluginStep struct {
	WorkflowID string
	Name       string
	Kind       string
	State      PluginStepState
	Input      json.RawMessage
	Result     json.RawMessage
	Error      string
	StartedAt  time.Time
	EndedAt    time.Time
}

// PluginWorkerFact is what plugin events need to know about a live worker.
type PluginWorkerFact struct {
	ID        SessionID
	ProjectID ProjectID
	Name      string
	Activity  Activity
	Turn      WorkerTurn
}

// PluginPRFact is what plugin events need to know about a worker's pull request.
type PluginPRFact struct {
	URL       string
	Number    int
	Title     string
	Branch    string
	HeadSHA   string
	CI        CIState
	Merged    bool
	Closed    bool
	SessionID SessionID
	ProjectID ProjectID
	Name      string
	// Review is the pull request's latest ended review round, if any.
	Review *PluginReviewFact
}

// PluginReviewFact is a pull request's latest review round that ended.
type PluginReviewFact struct {
	RoundID   string
	Reviewers []PluginReviewerFact
}

// PluginReviewerFact is how one reviewer of a round ended.
type PluginReviewerFact struct {
	Name   string
	Status RoundReviewerStatus
	Body   string
}

// PluginFacts is everything plugin events are derived from.
type PluginFacts struct {
	Workers []PluginWorkerFact
	PRs     []PluginPRFact
}

// PluginSeen is the last value of a subject that a plugin was told about.
type PluginSeen struct {
	Subject   string
	Value     string
	SessionID SessionID
}

const pluginWorkflowSource = "plugin-workflow:"

// PluginWorkflowSourceKey is the source key of a notification about a workflow.
func PluginWorkflowSourceKey(workflow, key string) string {
	return pluginWorkflowSource + workflow + ":" + key
}

// PluginWorkflowID returns the workflow a notification is about, or "".
func (r NotificationRecord) PluginWorkflowID() string {
	rest, ok := strings.CutPrefix(r.SourceKey, pluginWorkflowSource)
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, ":")
	return id
}
