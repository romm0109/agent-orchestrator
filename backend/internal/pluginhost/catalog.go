package pluginhost

import (
	"encoding/json"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// EventSpec is one event a plugin can listen to.
type EventSpec struct {
	Name string
	// Sample is the made-up event `ao plugin test` sends.
	Sample any
}

// ActionSpec is one action a plugin can ask for. In the ao object it is a
// method with the same name.
type ActionSpec struct {
	Name string
	// Validate refuses input the action can't use. Optional.
	Validate func(input json.RawMessage) error
	// Sample is what the stand-in app of `ao plugin test` answers.
	Sample any
	// StepOnly marks an action that exists only on the event object, as a step.
	StepOnly bool
}

// WorkerEvent is the data every event has.
type WorkerEvent struct {
	WorkerID   domain.SessionID `json:"workerId"`
	WorkerName string           `json:"workerName"`
	ProjectID  domain.ProjectID `json:"projectId"`
}

// PREvent is the data of the pull request and CI events.
type PREvent struct {
	WorkerEvent
	PR PREventPR `json:"pr"`
}

// PREventPR is the pull request an event is about.
type PREventPR struct {
	URL     string `json:"url"`
	Number  int    `json:"number"`
	Title   string `json:"title"`
	Branch  string `json:"branch"`
	HeadSHA string `json:"headSha"`
}

// ReviewEvent is the data of review.finished.
type ReviewEvent struct {
	PREvent
	Review ReviewEventReview `json:"review"`
}

// ReviewEventReview is how a review ended.
type ReviewEventReview struct {
	// Reviewer is the custom reviewer's name, or empty for the built-in one.
	Reviewer string `json:"reviewer,omitempty"`
	// Verdict is approved, changes_requested, or failed when there is no review.
	Verdict string `json:"verdict"`
	Body    string `json:"body"`
	// Reviews is what each reviewer said, for review.finished.
	Reviews []ReviewEventReview `json:"reviews,omitempty"`
}

// The events. All of them are about one worker.
const (
	EventWorkerStarted    = "worker.started"
	EventWorkerFinished   = "worker.finished"
	EventWorkerNeedsInput = "worker.needsInput"
	EventPROpened         = "pr.opened"
	EventPRUpdated        = "pr.updated"
	EventPRMerged         = "pr.merged"
	EventCIFailed         = "ci.failed"
	EventCIPassed         = "ci.passed"
	EventReviewFinished   = "review.finished"
)

// The actions.
const (
	ActionRun         = "run"
	ActionReview      = "review"
	ActionAsk         = "ask"
	ActionSendBack    = "sendBack"
	ActionMessage     = "message"
	ActionStartWorker = "startWorker"
	ActionNotify      = "notify"
)

var (
	sampleWorker = WorkerEvent{WorkerID: "sample-1", WorkerName: "Sample worker", ProjectID: "sample"}
	samplePR     = PREvent{WorkerEvent: sampleWorker, PR: PREventPR{
		URL: "https://github.com/sample/app/pull/1", Number: 1, Title: "Sample pull request", Branch: "sample", HeadSHA: "0123456789abcdef0123456789abcdef01234567",
	}}
	sampleReview = ReviewEvent{PREvent: samplePR, Review: ReviewEventReview{
		Verdict: "approved", Body: "Looks good.", Reviews: []ReviewEventReview{{Reviewer: "Sample reviewer", Verdict: "approved", Body: "Looks good."}},
	}}
)

func check[T any](read func(json.RawMessage) (T, error)) func(json.RawMessage) error {
	return func(input json.RawMessage) error {
		_, err := read(input)
		return err
	}
}

// Events, Actions and Places (ui.go) are everything this version offers. A plugin that
// lists anything else in uses is refused.
var (
	Events = []EventSpec{
		{Name: EventWorkerStarted, Sample: sampleWorker},
		{Name: EventWorkerFinished, Sample: sampleWorker},
		{Name: EventWorkerNeedsInput, Sample: sampleWorker},
		{Name: EventPROpened, Sample: samplePR},
		{Name: EventPRUpdated, Sample: samplePR},
		{Name: EventPRMerged, Sample: samplePR},
		{Name: EventCIFailed, Sample: samplePR},
		{Name: EventCIPassed, Sample: samplePR},
		{Name: EventReviewFinished, Sample: sampleReview},
	}
	Actions = []ActionSpec{
		{Name: ActionRun, StepOnly: true, Validate: check(ReadRun), Sample: RunResult{OK: true, Output: "Sample output\n"}},
		{Name: ActionReview, StepOnly: true, Validate: check(ReadReview), Sample: ReviewResult{Verdict: "approved", Body: "Looks good."}},
		{Name: ActionAsk, StepOnly: true, Validate: check(ReadAsk)},
		{Name: ActionSendBack, StepOnly: true, Validate: check(ReadSendBack)},
		{Name: ActionMessage, Validate: check(ReadMessage)},
		{Name: ActionStartWorker, Validate: check(ReadStartWorker), Sample: StartWorkerResult{WorkerID: "sample-2"}},
		{Name: ActionNotify, Validate: check(ReadNotify)},
	}
)

// Event returns an event's spec.
func Event(name string) (EventSpec, bool) {
	i := slices.IndexFunc(Events, func(e EventSpec) bool { return e.Name == name })
	if i < 0 {
		return EventSpec{}, false
	}
	return Events[i], true
}

// Action returns an action's spec.
func Action(name string) (ActionSpec, bool) {
	i := slices.IndexFunc(Actions, func(a ActionSpec) bool { return a.Name == name })
	if i < 0 {
		return ActionSpec{}, false
	}
	return Actions[i], true
}
